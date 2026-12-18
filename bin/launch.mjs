#!/usr/bin/env node
// Copyright 2026 Daniela Petruzalek
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

import { spawn } from 'node:child_process';
import crypto from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

export const PLUGIN_NAME = 'game-studio';
export const BINARY_BASE_NAME = 'game-studio-mcp';
export const DEFAULT_REPO = 'danicat/game-studio';
export const CHECKSUMS_TIMEOUT_MS = 30_000;
export const BINARY_TIMEOUT_MS = 120_000;

const LOCAL_BUILD_HINT = 'Build locally from a source checkout with "npm run build:mcp".';

const OS_MAP = Object.freeze({
  darwin: 'darwin',
  linux: 'linux',
  win32: 'windows',
});

const ARCH_MAP = Object.freeze({
  arm64: 'arm64',
  x64: 'amd64',
});

const defaultFsOps = Object.freeze({
  accessSync: fs.accessSync,
  chmodSync: fs.chmodSync,
  mkdirSync: fs.mkdirSync,
  readdirSync: fs.readdirSync,
  readFileSync: fs.readFileSync,
  renameSync: fs.renameSync,
  statSync: fs.statSync,
  unlinkSync: fs.unlinkSync,
  writeFileSync: fs.writeFileSync,
});

export function isUnexpandedPlaceholder(value) {
  if (typeof value !== 'string') return true;
  const trimmed = value.trim();
  if (!trimmed) return true;
  return /^\$\{[^}]+\}$/.test(trimmed);
}

function cleanValue(value) {
  if (isUnexpandedPlaceholder(value)) return '';
  return value.trim();
}

export function parsePluginDataArg(argv = []) {
  let result = '';
  for (let i = 0; i < argv.length; i += 1) {
    const arg = argv[i];
    if (typeof arg !== 'string') continue;
    if (arg.startsWith('--data-dir=')) {
      const val = cleanValue(arg.slice('--data-dir='.length));
      if (val) result = val;
    } else if (arg.startsWith('--data_dir=')) {
      const val = cleanValue(arg.slice('--data_dir='.length));
      if (val) result = val;
    } else if (arg === '--data-dir' || arg === '--data_dir') {
      const next = argv[i + 1];
      if (typeof next === 'string' && !next.startsWith('--')) {
        const val = cleanValue(next);
        if (val) result = val;
        i += 1;
      }
    }
  }
  return result;
}

export function resolvePlatform(platform = process.platform, arch = process.arch) {
  const mappedOs = OS_MAP[platform];
  const mappedArch = ARCH_MAP[arch];
  if (!mappedOs || !mappedArch) {
    throw new Error(
      `[${PLUGIN_NAME}] Unsupported platform or architecture: ${platform}/${arch}. ${LOCAL_BUILD_HINT}`,
    );
  }
  return {
    os: mappedOs,
    arch: mappedArch,
    ext: platform === 'win32' ? '.exe' : '',
  };
}

export function resolveCacheDir({
  env = process.env,
  argv = [],
  platform = process.platform,
  homeDir = os.homedir(),
} = {}) {
  const pathImpl = platform === 'win32' ? path.win32 : path.posix;
  const envDataDir = cleanValue(env?.PLUGIN_DATA);
  const argDataDir = parsePluginDataArg(argv);
  const pluginDataDir = envDataDir || argDataDir;

  if (pluginDataDir) {
    return pathImpl.join(pluginDataDir, 'bin');
  }

  const resolvedHome = cleanValue(homeDir);
  if (platform === 'darwin') {
    if (!resolvedHome) {
      throw new Error(
        `[${PLUGIN_NAME}] Unable to determine user home directory for cache path. Set PLUGIN_DATA or pass --data-dir.`,
      );
    }
    return pathImpl.join(resolvedHome, 'Library', 'Caches', PLUGIN_NAME, 'bin');
  }

  if (platform === 'win32') {
    const localAppData = cleanValue(env?.LOCALAPPDATA);
    if (localAppData) {
      return pathImpl.join(localAppData, PLUGIN_NAME, 'Cache', 'bin');
    }
    if (!resolvedHome) {
      throw new Error(
        `[${PLUGIN_NAME}] Unable to determine LOCALAPPDATA or home directory for cache path. Set PLUGIN_DATA or pass --data-dir.`,
      );
    }
    return pathImpl.join(resolvedHome, 'AppData', 'Local', PLUGIN_NAME, 'Cache', 'bin');
  }

  // Linux and other POSIX systems: ${XDG_CACHE_HOME:-~/.cache}/game-studio/bin
  const xdgCacheHome = cleanValue(env?.XDG_CACHE_HOME);
  if (xdgCacheHome) {
    return pathImpl.join(xdgCacheHome, PLUGIN_NAME, 'bin');
  }
  if (!resolvedHome) {
    throw new Error(
      `[${PLUGIN_NAME}] Unable to determine XDG_CACHE_HOME or home directory for cache path. Set PLUGIN_DATA or pass --data-dir.`,
    );
  }
  return pathImpl.join(resolvedHome, '.cache', PLUGIN_NAME, 'bin');
}

export function parseGitHubRepo(repoField) {
  if (!repoField) return '';
  const raw = typeof repoField === 'string' ? repoField : repoField?.url;
  if (typeof raw !== 'string') return '';
  const trimmed = raw.trim();
  if (!trimmed) return '';

  const shortMatch = trimmed.match(/^(?:github:)?([A-Za-z0-9_.-]+\/[A-Za-z0-9_.-]+?)(?:\.git)?$/);
  if (shortMatch) return shortMatch[1];

  const urlMatch = trimmed.match(/github\.com[:/]([A-Za-z0-9_.-]+\/[A-Za-z0-9_.-]+?)(?:\.git)?(?:\/.*)?$/i);
  if (urlMatch) return urlMatch[1];

  return '';
}

export function readPluginManifest(pluginRoot, fsOps = defaultFsOps) {
  const pluginJsonPath = path.join(pluginRoot, 'plugin.json');
  let pluginMeta;
  try {
    pluginMeta = JSON.parse(fsOps.readFileSync(pluginJsonPath, 'utf8'));
  } catch (err) {
    throw new Error(
      `[${PLUGIN_NAME}] Failed to read ${pluginJsonPath}: ${err.message}. ${LOCAL_BUILD_HINT}`,
    );
  }

  const version = typeof pluginMeta.version === 'string'
    ? pluginMeta.version.trim().replace(/^v/, '')
    : '';
  if (!version) {
    throw new Error(
      `[${PLUGIN_NAME}] Missing "version" in ${pluginJsonPath}. ${LOCAL_BUILD_HINT}`,
    );
  }

  let repo = parseGitHubRepo(pluginMeta.repository);
  if (!repo) {
    const pkgJsonPath = path.join(pluginRoot, 'package.json');
    try {
      const pkgMeta = JSON.parse(fsOps.readFileSync(pkgJsonPath, 'utf8'));
      repo = parseGitHubRepo(pkgMeta.repository);
    } catch {
      // package.json is optional in installed plugin bundles.
    }
  }
  if (!repo) {
    repo = DEFAULT_REPO;
  }

  return { version, repo };
}

export function parseChecksums(text) {
  const map = new Map();
  if (typeof text !== 'string') return map;
  for (const rawLine of text.split(/\r?\n/)) {
    const line = rawLine.trim();
    if (!line || line.startsWith('#')) continue;
    const match = line.match(/^([a-fA-F0-9]{64})\s+\*?(.+)$/);
    if (!match) continue;
    const hash = match[1].toLowerCase();
    const filename = match[2].trim().replace(/^\.\//, '');
    if (filename) {
      map.set(filename, hash);
    }
  }
  return map;
}

export function sha256Buffer(buf) {
  return crypto.createHash('sha256').update(buf).digest('hex');
}

export function sha256File(filePath, fsOps = defaultFsOps) {
  const data = fsOps.readFileSync(filePath);
  return sha256Buffer(data);
}

export function findLocalDevBinary(pluginRoot, platform = process.platform, fsOps = defaultFsOps) {
  const ext = platform === 'win32' ? '.exe' : '';
  const candidate = path.join(pluginRoot, 'bin', `${BINARY_BASE_NAME}${ext}`);
  try {
    const stat = fsOps.statSync(candidate);
    if (!stat.isFile()) return null;
    if (platform !== 'win32') {
      fsOps.accessSync(candidate, fs.constants.X_OK);
    }
    return candidate;
  } catch {
    return null;
  }
}

export function pruneOldBinaries(cacheDir, currentFilename, fsOps = defaultFsOps) {
  const pruned = [];
  let entries;
  try {
    entries = fsOps.readdirSync(cacheDir);
  } catch {
    return pruned;
  }

  const prefix = `${BINARY_BASE_NAME}-v`;
  for (const entry of entries) {
    if (!entry.startsWith(prefix) || entry === currentFilename) continue;
    const fullPath = path.join(cacheDir, entry);
    try {
      fsOps.unlinkSync(fullPath);
      pruned.push(entry);
    } catch (err) {
      if (err && (err.code === 'ENOENT' || err.code === 'EBUSY' || err.code === 'EPERM')) {
        continue;
      }
      // Best-effort cleanup must never block server startup.
    }
  }
  return pruned;
}

function safeUnlink(filePath, fsOps = defaultFsOps) {
  try {
    fsOps.unlinkSync(filePath);
  } catch {
    // Ignore cleanup errors.
  }
}

function isFilePresent(filePath, fsOps = defaultFsOps) {
  try {
    return fsOps.statSync(filePath).isFile();
  } catch {
    return false;
  }
}

async function fetchWithTimeout(fetchImpl, url, timeoutMs) {
  let res;
  try {
    res = await fetchImpl(url, {
      redirect: 'follow',
      signal: AbortSignal.timeout(timeoutMs),
    });
  } catch (err) {
    throw new Error(
      `[${PLUGIN_NAME}] Network error downloading ${url}: ${err.message}. ${LOCAL_BUILD_HINT}`,
    );
  }

  if (!res.ok) {
    throw new Error(
      `[${PLUGIN_NAME}] Failed to download ${url} (HTTP ${res.status} ${res.statusText || ''}). ${LOCAL_BUILD_HINT}`.replace(' )', ')'),
    );
  }
  return res;
}

export function defaultPluginRoot(metaUrl = import.meta.url) {
  const scriptPath = fs.realpathSync(fileURLToPath(metaUrl));
  return path.resolve(path.dirname(scriptPath), '..');
}

export function isMainModule(metaUrl = import.meta.url, argv1 = process.argv[1]) {
  if (!argv1) return false;
  try {
    const selfPath = fs.realpathSync(fileURLToPath(metaUrl));
    const entryPath = fs.realpathSync(path.resolve(argv1));
    return selfPath === entryPath;
  } catch {
    return false;
  }
}

export async function ensureBinary({
  pluginRoot = defaultPluginRoot(),
  env = process.env,
  argv = process.argv.slice(2),
  platform = process.platform,
  arch = process.arch,
  homeDir = os.homedir(),
  fetchImpl = globalThis.fetch,
  stderr = process.stderr,
  fsOps = defaultFsOps,
} = {}) {
  const ops = { ...defaultFsOps, ...fsOps };

  // Step 1: Read-only check for a local dev build in ${PLUGIN_ROOT}/bin/.
  const localDevBinary = findLocalDevBinary(pluginRoot, platform, ops);
  if (localDevBinary) {
    return { binaryPath: localDevBinary, source: 'local-dev' };
  }

  // Step 2: Resolve writable cache directory (never ${PLUGIN_ROOT}, never os.tmpdir()).
  const { os: targetOs, arch: targetArch, ext } = resolvePlatform(platform, arch);
  const { version, repo } = readPluginManifest(pluginRoot, ops);
  const cacheDir = resolveCacheDir({ env, argv, platform, homeDir });
  ops.mkdirSync(cacheDir, { recursive: true });

  // Step 3: Version-matched cache lookup.
  const cachedName = `${BINARY_BASE_NAME}-v${version}-${targetOs}-${targetArch}${ext}`;
  const targetPath = path.join(cacheDir, cachedName);
  if (isFilePresent(targetPath, ops)) {
    pruneOldBinaries(cacheDir, cachedName, ops);
    return { binaryPath: targetPath, source: 'cache' };
  }

  // Step 4: Atomic, race-safe download and SHA-256 verification.
  const assetName = `${BINARY_BASE_NAME}-${targetOs}-${targetArch}${ext}`;
  const baseUrlOverride = cleanValue(env?.GAME_STUDIO_RELEASE_BASE_URL).replace(/\/+$/, '');
  const baseUrl = baseUrlOverride || `https://github.com/${repo}/releases/download/v${version}`;
  const checksumsUrl = `${baseUrl}/checksums.txt`;
  const assetUrl = `${baseUrl}/${assetName}`;

  if (typeof fetchImpl !== 'function') {
    throw new Error(
      `[${PLUGIN_NAME}] Global fetch API is unavailable (Node 18+ required). ${LOCAL_BUILD_HINT}`,
    );
  }

  stderr?.write?.(`[${PLUGIN_NAME}] Fetching release checksums for v${version}...\n`);
  const checksumsRes = await fetchWithTimeout(fetchImpl, checksumsUrl, CHECKSUMS_TIMEOUT_MS);
  const checksumsText = await checksumsRes.text();
  const checksums = parseChecksums(checksumsText);
  const expectedHash = checksums.get(assetName);
  if (!expectedHash) {
    throw new Error(
      `[${PLUGIN_NAME}] Checksum entry for ${assetName} not found in ${checksumsUrl}. ${LOCAL_BUILD_HINT}`,
    );
  }

  stderr?.write?.(`[${PLUGIN_NAME}] Downloading ${assetName} (v${version})...\n`);
  const binaryRes = await fetchWithTimeout(fetchImpl, assetUrl, BINARY_TIMEOUT_MS);
  const binaryBuffer = Buffer.from(await binaryRes.arrayBuffer());

  const tmpName = `.${cachedName}.tmp-${process.pid}-${crypto.randomBytes(6).toString('hex')}`;
  const tmpPath = path.join(cacheDir, tmpName);
  let installed = false;

  try {
    ops.writeFileSync(tmpPath, binaryBuffer);
    const actualHash = sha256Buffer(binaryBuffer);
    if (actualHash !== expectedHash) {
      throw new Error(
        `[${PLUGIN_NAME}] SHA-256 mismatch for ${assetName} from ${assetUrl}: expected ${expectedHash}, got ${actualHash}. Refusing to install unverified binary. ${LOCAL_BUILD_HINT}`,
      );
    }

    if (platform !== 'win32') {
      ops.chmodSync(tmpPath, 0o755);
    }

    try {
      ops.renameSync(tmpPath, targetPath);
      installed = true;
    } catch (renameErr) {
      const code = renameErr?.code;
      if (
        (code === 'EEXIST' || code === 'EPERM' || code === 'EBUSY') &&
        isFilePresent(targetPath, ops) &&
        sha256File(targetPath, ops) === expectedHash
      ) {
        // Another concurrent launch installed the verified binary first.
        safeUnlink(tmpPath, ops);
        installed = true;
      } else {
        throw renameErr;
      }
    }
  } finally {
    if (!installed) {
      safeUnlink(tmpPath, ops);
    }
  }

  // Step 5: Safe pruning of older cached versions in cacheDir.
  pruneOldBinaries(cacheDir, cachedName, ops);
  return { binaryPath: targetPath, source: 'download' };
}

export async function main(argv = process.argv.slice(2)) {
  const { binaryPath } = await ensureBinary({ argv });
  const child = spawn(binaryPath, argv, {
    stdio: 'inherit',
    env: process.env,
  });

  const forwardSignal = (sig) => {
    if (!child.killed) {
      try {
        child.kill(sig);
      } catch {
        // Child may already have exited.
      }
    }
  };

  process.on('SIGINT', () => forwardSignal('SIGINT'));
  process.on('SIGTERM', () => forwardSignal('SIGTERM'));

  child.on('error', (err) => {
    process.stderr.write(`[${PLUGIN_NAME}] Failed to launch ${binaryPath}: ${err.message}\n`);
    process.exit(1);
  });

  child.on('exit', (code, signal) => {
    if (signal) {
      process.kill(process.pid, signal);
      return;
    }
    process.exit(code ?? 1);
  });
}

if (isMainModule()) {
  main().catch((err) => {
    process.stderr.write(`${err?.message || String(err)}\n`);
    process.exit(1);
  });
}
