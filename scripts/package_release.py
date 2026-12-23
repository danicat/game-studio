#!/usr/bin/env python3
# Copyright 2026 Daniela Petruzalek
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

"""Package and verify Game Studio release binaries, archives, and checksums."""

from __future__ import annotations

import argparse
import hashlib
import io
import json
import os
import pathlib
import re
import shutil
import stat
import struct
import subprocess
import sys
import tarfile
import zipfile

PROJECT_NAME = "game-studio"
BINARY_NAME = "game-studio-mcp"
REPO_ROOT = pathlib.Path(__file__).resolve().parent.parent

SEMVER_RE = re.compile(r"^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$")

TARGETS: tuple[tuple[str, str], ...] = (
    ("darwin", "amd64"),
    ("darwin", "arm64"),
    ("linux", "amd64"),
    ("linux", "arm64"),
    ("windows", "amd64"),
    ("windows", "arm64"),
)

BUNDLE_FILES: tuple[str, ...] = (
    "LICENSE",
    "README.md",
    "assets/logo.svg",
    "bin/launch.config.json",
    "bin/launch.mjs",
    "mcp_config.json",
    "plugin.json",
)

BUNDLE_DIRS: tuple[str, ...] = ("rules", "skills")
EXECUTABLE_REL_PATHS: frozenset[str] = frozenset({
    "bin/game-studio-mcp",
    "bin/game-studio-mcp.exe",
    "bin/launch.mjs",
})

ZIP_FIXED_TIME = (2026, 1, 1, 0, 0, 0)


def die(msg: str) -> None:
    print(f"ERROR: {msg}", file=sys.stderr)
    sys.exit(1)


def normalize_version(raw: str) -> str:
    ver = raw.strip()
    if ver.startswith("v"):
        ver = ver[1:]
    if not SEMVER_RE.match(ver):
        die(f"Invalid release version {raw!r}; expected semver like 0.10.0 or 0.10.0-rc.1.")
    return ver


def raw_binary_name(version: str, os_name: str, arch: str) -> str:
    ext = ".exe" if os_name == "windows" else ""
    return f"{BINARY_NAME}-v{version}-{os_name}-{arch}{ext}"


def archive_name(version: str, os_name: str, arch: str) -> str:
    ext = "zip" if os_name == "windows" else "tar.gz"
    return f"{PROJECT_NAME}_{version}_{os_name}_{arch}.{ext}"


def tracked_dir_files(directory: str) -> list[str]:
    """Return sorted git-tracked relative paths under directory (prevents untracked leaks)."""
    proc = subprocess.run(
        ["git", "-C", str(REPO_ROOT), "ls-files", "-z", "--", directory],
        check=True,
        capture_output=True,
    )
    entries = sorted(
        entry for entry in proc.stdout.decode("utf-8").split("\x00")
        if entry and (REPO_ROOT / entry).is_file()
    )
    if not entries:
        die(f"No git-tracked files found under {directory}/.")
    return entries


def bundle_repo_files() -> list[str]:
    files = list(BUNDLE_FILES)
    for rel in files:
        if not (REPO_ROOT / rel).is_file():
            die(f"Required bundle file missing: {rel}")
    for d in BUNDLE_DIRS:
        files.extend(tracked_dir_files(d))
    if "rules/AGENTS.md" not in files:
        die("Required file rules/AGENTS.md is not tracked in git.")
    return sorted(set(files))


def sha256_file(path: pathlib.Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as f:
        for chunk in iter(lambda: f.read(65536), b""):
            digest.update(chunk)
    return digest.hexdigest()


def verify_binary_header(path: pathlib.Path, os_name: str, arch: str) -> None:
    """Verify compiled binary magic bytes and CPU architecture match target."""
    if not path.is_file() or path.stat().st_size < 64:
        die(f"Binary {path} is missing or truncated.")
    with path.open("rb") as f:
        head = f.read(512)

    if os_name == "darwin":
        magic = struct.unpack_from("<I", head, 0)[0]
        if magic not in (0xFEEDFACF, 0xCFFAEDFE):
            die(f"{path.name}: expected 64-bit Mach-O binary, got magic 0x{magic:08x}.")
        endian = "<" if magic == 0xFEEDFACF else ">"
        cputype = struct.unpack_from(f"{endian}I", head, 4)[0]
        expected = {"arm64": 0x0100000C, "amd64": 0x01000007}[arch]
        if cputype != expected:
            die(f"{path.name}: Mach-O cputype 0x{cputype:08x} != expected 0x{expected:08x} for darwin/{arch}.")
    elif os_name == "linux":
        if head[:4] != b"\x7fELF":
            die(f"{path.name}: expected ELF binary.")
        e_machine = struct.unpack_from("<H", head, 18)[0]
        expected = {"amd64": 0x003E, "arm64": 0x00B7}[arch]
        if e_machine != expected:
            die(f"{path.name}: ELF e_machine 0x{e_machine:04x} != expected 0x{expected:04x} for linux/{arch}.")
    elif os_name == "windows":
        if head[:2] != b"MZ":
            die(f"{path.name}: expected PE/MZ binary.")
        pe_off = struct.unpack_from("<I", head, 0x3C)[0]
        if pe_off + 6 > len(head):
            with path.open("rb") as f:
                f.seek(pe_off)
                pe_head = f.read(6)
        else:
            pe_head = head[pe_off : pe_off + 6]
        if pe_head[:4] != b"PE\x00\x00":
            die(f"{path.name}: missing PE signature.")
        machine = struct.unpack_from("<H", pe_head, 4)[0]
        expected = {"amd64": 0x8664, "arm64": 0xAA64}[arch]
        if machine != expected:
            die(f"{path.name}: PE machine 0x{machine:04x} != expected 0x{expected:04x} for windows/{arch}.")
    else:
        die(f"Unsupported OS {os_name!r}.")


def cmd_resolve_version(args: argparse.Namespace) -> None:
    ref = os.environ.get("GITHUB_REF", "")
    ref_name = os.environ.get("GITHUB_REF_NAME", "")
    if ref.startswith("refs/tags/v") and ref_name:
        version = normalize_version(ref_name)
    else:
        manifest = json.loads((REPO_ROOT / "plugin.json").read_text(encoding="utf-8"))
        version = normalize_version(str(manifest.get("version", "")))

    lines = [f"version={version}", f"tag=v{version}"]
    if args.github_output:
        gh_out = os.environ.get("GITHUB_OUTPUT")
        if not gh_out:
            die("GITHUB_OUTPUT environment variable is not set.")
        with open(gh_out, "a", encoding="utf-8") as f:
            for line in lines:
                f.write(line + "\n")
    for line in lines:
        print(line)


def cmd_verify_manifest(args: argparse.Namespace) -> None:
    expected = normalize_version(args.version)
    errors: list[str] = []

    for rel in ("plugin.json", "package.json"):
        actual = json.loads((REPO_ROOT / rel).read_text(encoding="utf-8")).get("version")
        if actual != expected:
            errors.append(f"{rel}: version={actual!r} != {expected!r}")

    server_src = (REPO_ROOT / "mcp" / "server.go").read_text(encoding="utf-8")
    m = re.search(r'^var\s+version\s*=\s*"([^"]+)"', server_src, re.MULTILINE)
    server_ver = m.group(1) if m else None
    if server_ver != expected:
        errors.append(f"mcp/server.go: version={server_ver!r} != {expected!r}")

    skill_files = sorted((REPO_ROOT / "skills").glob("*/SKILL.md"))
    if not skill_files:
        errors.append("skills/*/SKILL.md: no skill manifests found")
    for skill_path in skill_files:
        skill_src = skill_path.read_text(encoding="utf-8")
        sm = re.search(r'^\s*version:\s*"([^"]+)"', skill_src, re.MULTILINE)
        skill_ver = sm.group(1) if sm else None
        if skill_ver != expected:
            rel = skill_path.relative_to(REPO_ROOT).as_posix()
            errors.append(f"{rel}: version={skill_ver!r} != {expected!r}")

    if errors:
        for err in errors:
            print(f"ERROR: {err}", file=sys.stderr)
        sys.exit(1)

    print(
        f"Verified manifest parity for v{expected} "
        f"(plugin.json, package.json, mcp/server.go, {len(skill_files)} skills)."
    )


def cmd_package(args: argparse.Namespace) -> None:
    version = normalize_version(args.version)
    target = (args.os, args.arch)
    if target not in TARGETS:
        die(f"Unsupported target '{args.os}/{args.arch}'.")

    bin_path = pathlib.Path(args.binary).resolve()
    verify_binary_header(bin_path, args.os, args.arch)

    out_dir = pathlib.Path(args.out_dir).resolve()
    out_dir.mkdir(parents=True, exist_ok=True)

    raw_name = raw_binary_name(version, args.os, args.arch)
    raw_dest = out_dir / raw_name
    shutil.copyfile(bin_path, raw_dest)
    raw_dest.chmod(0o755)

    ext = ".exe" if args.os == "windows" else ""
    bin_rel = f"bin/{BINARY_NAME}{ext}"
    repo_files = bundle_repo_files()
    entries: list[tuple[str, pathlib.Path]] = [(rel, REPO_ROOT / rel) for rel in repo_files]
    entries.append((bin_rel, bin_path))
    entries.sort(key=lambda item: item[0])

    arch_file = archive_name(version, args.os, args.arch)
    arch_dest = out_dir / arch_file

    if args.os == "windows":
        with zipfile.ZipFile(arch_dest, "w", compression=zipfile.ZIP_DEFLATED, compresslevel=6) as zf:
            for rel, src in entries:
                mode = 0o755 if rel in EXECUTABLE_REL_PATHS else 0o644
                zinfo = zipfile.ZipInfo(filename=rel, date_time=ZIP_FIXED_TIME)
                zinfo.compress_type = zipfile.ZIP_DEFLATED
                zinfo.external_attr = (stat.S_IFREG | mode) << 16
                zf.writestr(zinfo, src.read_bytes())
    else:
        with tarfile.open(arch_dest, "w:gz", format=tarfile.PAX_FORMAT, compresslevel=6) as tf:
            for rel, src in entries:
                data = src.read_bytes()
                tinfo = tarfile.TarInfo(name=rel)
                tinfo.size = len(data)
                tinfo.mode = 0o755 if rel in EXECUTABLE_REL_PATHS else 0o644
                tinfo.uid = 0
                tinfo.gid = 0
                tinfo.uname = ""
                tinfo.gname = ""
                tinfo.mtime = 0
                tinfo.pax_headers = {}
                tf.addfile(tinfo, io.BytesIO(data))

    print(f"Packaged {raw_name} and {arch_file} ({len(entries)} files)")


def cmd_verify_dist(args: argparse.Namespace) -> None:
    version = normalize_version(args.version)
    dist_dir = pathlib.Path(args.dist_dir).resolve()
    if not dist_dir.is_dir():
        die(f"Dist directory does not exist: {dist_dir}")

    checksums_path = dist_dir / "checksums.txt"
    if checksums_path.exists():
        checksums_path.unlink()

    expected_files: list[str] = []
    for os_name, arch in TARGETS:
        expected_files.append(raw_binary_name(version, os_name, arch))
        expected_files.append(archive_name(version, os_name, arch))
    expected_files.sort()

    actual_files = sorted(p.name for p in dist_dir.iterdir() if p.is_file())
    if actual_files != expected_files:
        missing = sorted(set(expected_files) - set(actual_files))
        extra = sorted(set(actual_files) - set(expected_files))
        die(f"Dist file mismatch (missing={missing}, extra={extra}).")

    common_required = set(bundle_repo_files())

    for os_name, arch in TARGETS:
        raw_path = dist_dir / raw_binary_name(version, os_name, arch)
        verify_binary_header(raw_path, os_name, arch)

        bin_rel = f"bin/{BINARY_NAME}.exe" if os_name == "windows" else f"bin/{BINARY_NAME}"
        required = common_required | {bin_rel}
        arch_path = dist_dir / archive_name(version, os_name, arch)

        if os_name == "windows":
            with zipfile.ZipFile(arch_path, "r") as zf:
                names = {info.filename for info in zf.infolist() if not info.is_dir()}
                if names != required:
                    die(
                        f"{arch_path.name} layout mismatch "
                        f"(missing={sorted(required - names)}, extra={sorted(names - required)})."
                    )
                manifest = json.loads(zf.read("plugin.json").decode("utf-8"))
        else:
            with tarfile.open(arch_path, "r:gz") as tf:
                members = [m for m in tf.getmembers() if m.isfile()]
                names = {m.name for m in members}
                if names != required:
                    die(
                        f"{arch_path.name} layout mismatch "
                        f"(missing={sorted(required - names)}, extra={sorted(names - required)})."
                    )
                by_name = {m.name: m for m in members}
                for m in members:
                    bad_pax = [k for k in m.pax_headers if "xattr" in k.lower() or "apple" in k.lower()]
                    if bad_pax:
                        die(f"{arch_path.name} leaks extended attributes on {m.name}: {bad_pax}")
                for exec_rel in (bin_rel, "bin/launch.mjs"):
                    if not (by_name[exec_rel].mode & stat.S_IXUSR):
                        die(f"{arch_path.name}: {exec_rel} is not executable (mode={oct(by_name[exec_rel].mode)}).")
                extracted = tf.extractfile("plugin.json")
                if extracted is None:
                    die(f"{arch_path.name}: failed to read plugin.json.")
                manifest = json.loads(extracted.read().decode("utf-8"))

        if manifest.get("version") != version:
            die(f"{arch_path.name}: plugin.json version={manifest.get('version')!r} != {version!r}.")

    checksum_lines: list[str] = []
    expected_hashes: dict[str, str] = {}
    for filename in expected_files:
        digest = sha256_file(dist_dir / filename)
        expected_hashes[filename] = digest
        checksum_lines.append(f"{digest}  {filename}\n")
    checksums_path.write_text("".join(checksum_lines), encoding="utf-8")

    # Self-verify checksums.txt line by line.
    for line in checksums_path.read_text(encoding="utf-8").splitlines():
        parts = line.split("  ")
        if len(parts) != 2:
            die(f"Malformed checksums.txt line: {line!r}")
        recorded_hash, filename = parts
        actual_hash = sha256_file(dist_dir / filename)
        if recorded_hash != actual_hash or expected_hashes.get(filename) != actual_hash:
            die(f"Checksum verification failed for {filename}.")

    final_count = len([p for p in dist_dir.iterdir() if p.is_file()])
    if final_count != 13:
        die(f"Expected 13 final release files, found {final_count}.")

    print(
        f"Verified all 13 release assets for v{version} "
        f"(6 binary headers, 6 clean archives of {len(common_required) + 1} files each, checksums.txt)."
    )


def main() -> None:
    parser = argparse.ArgumentParser(description="Game Studio release packager and verifier.")
    sub = parser.add_subparsers(dest="command", required=True)

    p_ver = sub.add_parser("resolve-version", help="Resolve and validate release version.")
    p_ver.add_argument("--github-output", action="store_true", help="Append outputs to GITHUB_OUTPUT.")
    p_ver.set_defaults(func=cmd_resolve_version)

    p_man = sub.add_parser("verify-manifest", help="Check version parity across repo manifests.")
    p_man.add_argument("--version", required=True)
    p_man.set_defaults(func=cmd_verify_manifest)

    p_pkg = sub.add_parser("package", help="Package one target raw binary and archive.")
    p_pkg.add_argument("--version", required=True)
    p_pkg.add_argument("--os", required=True)
    p_pkg.add_argument("--arch", required=True)
    p_pkg.add_argument("--binary", required=True)
    p_pkg.add_argument("--out-dir", required=True)
    p_pkg.set_defaults(func=cmd_package)

    p_dist = sub.add_parser("verify-dist", help="Verify all 12 assets and generate checksums.txt.")
    p_dist.add_argument("--version", required=True)
    p_dist.add_argument("--dist-dir", required=True)
    p_dist.set_defaults(func=cmd_verify_dist)

    args = parser.parse_args()
    args.func(args)


if __name__ == "__main__":
    main()
