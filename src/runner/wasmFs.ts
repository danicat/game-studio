/**
 * Copyright 2026 Daniela Petruzalek
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     https://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

export interface WasmFSStatRecord {
  isDir: boolean;
  size: number;
  mode: number;
  mtimeMs: number;
}

export interface InstallReadOnlyWasmFSOptions {
  fsBaseUrl: string;
  fsCwd?: string;
  wasmToken: string;
  fetchImpl?: typeof fetch;
  targetGlobal?: Record<string, unknown>;
}

interface ErrnoError extends Error {
  code: string;
}

interface OpenFDRecord {
  path: string;
  stat: WasmFSStatRecord;
  pos: number;
  data: Uint8Array | null;
}

const FS_CONSTANTS = {
  O_WRONLY: 1,
  O_RDWR: 2,
  O_CREAT: 64,
  O_EXCL: 128,
  O_TRUNC: 512,
  O_APPEND: 1024,
  O_DIRECTORY: 65536,
} as const;

const WRITE_FLAG_MASK =
  FS_CONSTANTS.O_WRONLY |
  FS_CONSTANTS.O_RDWR |
  FS_CONSTANTS.O_CREAT |
  FS_CONSTANTS.O_TRUNC |
  FS_CONSTANTS.O_APPEND;

function makeErrno(code: string, message: string): ErrnoError {
  const err = new Error(message) as ErrnoError;
  err.code = code;
  return err;
}

/**
 * Resolves one or more virtual POSIX path segments relative to `/` so Go's
 * `syscall/fs_js.go` normalizes relative lookups (`data/HERO.CPK`, `./data`)
 * cleanly without escaping the build root.
 */
export function resolveVirtualPosixPath(...segments: string[]): string {
  const parts: string[] = [];
  for (const raw of segments) {
    if (typeof raw !== 'string' || raw.length === 0) {
      continue;
    }
    const normalized = raw.replace(/\\/g, '/');
    if (normalized.startsWith('/')) {
      parts.length = 0;
    }
    for (const seg of normalized.split('/')) {
      if (!seg || seg === '.') {
        continue;
      }
      if (seg === '..') {
        if (parts.length > 0) {
          parts.pop();
        }
        continue;
      }
      parts.push(seg);
    }
  }
  return '/' + parts.join('/');
}

/**
 * Resolves a virtual POSIX path relative to `cwd` inside the workspace jail `/`
 * and throws `EACCES` if `..` attempts to traverse above the workspace root.
 */
export function resolveVirtualPosixPathInCwd(cwd: string, rawPath: string): string {
  const normalizedCwd = resolveVirtualPosixPath('/', cwd || '/');
  const raw = typeof rawPath === 'string' ? rawPath.replace(/\\/g, '/') : '';
  const isAbs = raw.startsWith('/');
  const parts: string[] =
    !isAbs && normalizedCwd !== '/' ? normalizedCwd.slice(1).split('/').filter(Boolean) : [];

  for (const seg of raw.split('/')) {
    if (!seg || seg === '.') {
      continue;
    }
    if (seg === '..') {
      if (parts.length === 0) {
        throw makeErrno(
          'EACCES',
          `path "${rawPath}" escapes workspace root; open the parent repository folder in the Folder Switcher if this package reads sibling files via '../'`
        );
      }
      parts.pop();
      continue;
    }
    parts.push(seg);
  }
  return '/' + parts.join('/');
}

function toNodeStat(rec: WasmFSStatRecord) {
  const mtime = Number.isFinite(rec.mtimeMs) ? rec.mtimeMs : 0;
  const size = Number.isFinite(rec.size) ? rec.size : 0;
  const mode = Number.isFinite(rec.mode) ? rec.mode : rec.isDir ? 0o040555 : 0o100444;
  return {
    dev: 0,
    ino: 0,
    mode,
    nlink: 1,
    uid: 0,
    gid: 0,
    rdev: 0,
    size,
    blksize: 4096,
    blocks: Math.ceil(size / 512),
    atimeMs: mtime,
    mtimeMs: mtime,
    ctimeMs: mtime,
    birthtimeMs: mtime,
    isDirectory: () => Boolean(rec.isDir),
    isFile: () => !rec.isDir,
    isSymbolicLink: () => false,
  };
}

/**
 * Installs a strictly read-only `globalThis.fs` + `globalThis.process.cwd` +
 * `globalThis.path.resolve` shim backed by the authenticated loopback `/playtest/fs`
 * endpoint before `go.run(instance)` executes `syscall.init()`.
 */
export function installReadOnlyWasmFS(opts: InstallReadOnlyWasmFSOptions): void {
  const fsBaseUrl = (opts.fsBaseUrl || '').trim();
  const wasmToken = (opts.wasmToken || '').trim();
  if (!fsBaseUrl || !wasmToken) {
    return;
  }

  const target = opts.targetGlobal ?? (globalThis as unknown as Record<string, unknown>);
  const fetchFn = opts.fetchImpl ?? globalThis.fetch.bind(globalThis);
  const prevFs = target.fs as
    | {
        writeSync?: (fd: number, buf: Uint8Array) => number;
        write?: (
          fd: number,
          buf: Uint8Array,
          offset: number,
          length: number,
          position: number | null,
          cb: (err: Error | null, n?: number) => void
        ) => void;
      }
    | undefined;

  const decoder = new TextDecoder('utf-8');
  let outputBuf = '';
  const fallbackWriteSync = (_fd: number, buf: Uint8Array): number => {
    outputBuf += decoder.decode(buf);
    const nl = outputBuf.lastIndexOf('\n');
    if (nl !== -1) {
      console.log(outputBuf.substring(0, nl));
      outputBuf = outputBuf.substring(nl + 1);
    }
    return buf.length;
  };
  const writeSyncFn =
    prevFs && typeof prevFs.writeSync === 'function'
      ? prevFs.writeSync.bind(prevFs)
      : fallbackWriteSync;

  const statCache = new Map<string, WasmFSStatRecord | ErrnoError>();
  const readdirCache = new Map<string, string[] | ErrnoError>();
  const fileDataCache = new Map<string, Uint8Array>();
  const warnedEscapes = new Set<string>();
  const openFDs = new Map<number, OpenFDRecord>();
  let nextFD = 3;
  const normalizedCwd = resolveVirtualPosixPath('/', opts.fsCwd || '/');

  const resolveJailPath = (rawPath: string): string => {
    try {
      return resolveVirtualPosixPathInCwd(normalizedCwd, rawPath);
    } catch (err) {
      if (!warnedEscapes.has(rawPath)) {
        warnedEscapes.add(rawPath);
        console.warn(`[Playtest FS] ${err instanceof Error ? err.message : String(err)}`);
      }
      throw err;
    }
  };

  const buildOpUrl = (op: 'stat' | 'readdir' | 'read', virtualPath: string): string => {
    const sep = fsBaseUrl.includes('?') ? '&' : '?';
    return `${fsBaseUrl}${sep}op=${encodeURIComponent(op)}&path=${encodeURIComponent(virtualPath)}`;
  };

  const fetchHeaders: HeadersInit = {
    'X-Playtest-Token': wasmToken,
  };

  const parseErrorResponse = async (res: Response): Promise<ErrnoError> => {
    try {
      const payload = (await res.json()) as { code?: string; error?: string };
      const code = typeof payload?.code === 'string' && payload.code ? payload.code : '';
      const msg = typeof payload?.error === 'string' && payload.error ? payload.error : `HTTP ${res.status}`;
      if (code) {
        return makeErrno(code, msg);
      }
    } catch {
      // Fall through to status-derived errno mapping.
    }
    if (res.status === 404) return makeErrno('ENOENT', 'no such file or directory');
    if (res.status === 403) return makeErrno('EACCES', 'permission denied');
    if (res.status === 400) return makeErrno('EINVAL', 'invalid argument');
    return makeErrno('EIO', `filesystem bridge returned HTTP ${res.status}`);
  };

  const fetchStat = async (rawPath: string): Promise<WasmFSStatRecord> => {
    const virtualPath = resolveJailPath(rawPath);
    const cached = statCache.get(virtualPath);
    if (cached) {
      if (cached instanceof Error) {
        throw cached;
      }
      return cached;
    }
    const res = await fetchFn(buildOpUrl('stat', virtualPath), {
      cache: 'no-store',
      headers: fetchHeaders,
    });
    if (!res.ok) {
      const err = await parseErrorResponse(res);
      statCache.set(virtualPath, err);
      throw err;
    }
    const rec = (await res.json()) as WasmFSStatRecord;
    statCache.set(virtualPath, rec);
    return rec;
  };

  const fetchReaddir = async (rawPath: string): Promise<string[]> => {
    const virtualPath = resolveJailPath(rawPath);
    const cached = readdirCache.get(virtualPath);
    if (cached) {
      if (cached instanceof Error) {
        throw cached;
      }
      return cached;
    }
    const res = await fetchFn(buildOpUrl('readdir', virtualPath), {
      cache: 'no-store',
      headers: fetchHeaders,
    });
    if (!res.ok) {
      const err = await parseErrorResponse(res);
      readdirCache.set(virtualPath, err);
      throw err;
    }
    const payload = (await res.json()) as { entries?: string[] };
    const entries = Array.isArray(payload?.entries) ? payload.entries : [];
    readdirCache.set(virtualPath, entries);
    return entries;
  };

  const fetchFileData = async (rawPath: string): Promise<Uint8Array> => {
    const virtualPath = resolveJailPath(rawPath);
    const cached = fileDataCache.get(virtualPath);
    if (cached) {
      return cached;
    }
    const res = await fetchFn(buildOpUrl('read', virtualPath), {
      cache: 'no-store',
      headers: fetchHeaders,
    });
    if (!res.ok) {
      throw await parseErrorResponse(res);
    }
    const bytes = new Uint8Array(await res.arrayBuffer());
    fileDataCache.set(virtualPath, bytes);
    return bytes;
  };

  const erofs = () => makeErrno('EROFS', 'read-only workspace filesystem');
  const enosys = () => makeErrno('ENOSYS', 'not implemented');

  const fsShim = {
    constants: { ...FS_CONSTANTS },
    writeSync(fd: number, buf: Uint8Array): number {
      if (fd === 1 || fd === 2) {
        return writeSyncFn(fd, buf);
      }
      throw erofs();
    },
    write(
      fd: number,
      buf: Uint8Array,
      offset: number,
      length: number,
      position: number | null,
      callback: (err: Error | null, n?: number) => void
    ): void {
      if (fd === 1 || fd === 2) {
        if (offset !== 0 || length !== buf.length || position !== null) {
          callback(enosys());
          return;
        }
        try {
          const n = writeSyncFn(fd, buf);
          callback(null, n);
        } catch (err) {
          callback(err instanceof Error ? err : makeErrno('EIO', String(err)));
        }
        return;
      }
      callback(erofs());
    },
    open(
      path: string,
      flags: number,
      _mode: number,
      callback: (err: Error | null, fd?: number) => void
    ): void {
      if (typeof flags === 'number' && (flags & WRITE_FLAG_MASK) !== 0) {
        callback(erofs());
        return;
      }
      void fetchStat(path).then(
        (st) => {
          if (typeof flags === 'number' && (flags & FS_CONSTANTS.O_DIRECTORY) !== 0 && !st.isDir) {
            callback(makeErrno('ENOTDIR', 'not a directory'));
            return;
          }
          const fd = nextFD++;
          const normPath = resolveVirtualPosixPathInCwd(normalizedCwd, path);
          openFDs.set(fd, {
            path: normPath,
            stat: st,
            pos: 0,
            data: null,
          });
          callback(null, fd);
        },
        (err) => {
          callback(err instanceof Error ? err : makeErrno('EIO', String(err)));
        }
      );
    },
    close(fd: number, callback: (err: Error | null) => void): void {
      if (!openFDs.delete(fd)) {
        callback(makeErrno('EBADF', 'bad file descriptor'));
        return;
      }
      callback(null);
    },
    stat(path: string, callback: (err: Error | null, st?: ReturnType<typeof toNodeStat>) => void): void {
      void fetchStat(path).then(
        (st) => callback(null, toNodeStat(st)),
        (err) => callback(err instanceof Error ? err : makeErrno('EIO', String(err)))
      );
    },
    lstat(path: string, callback: (err: Error | null, st?: ReturnType<typeof toNodeStat>) => void): void {
      void fetchStat(path).then(
        (st) => callback(null, toNodeStat(st)),
        (err) => callback(err instanceof Error ? err : makeErrno('EIO', String(err)))
      );
    },
    fstat(fd: number, callback: (err: Error | null, st?: ReturnType<typeof toNodeStat>) => void): void {
      const entry = openFDs.get(fd);
      if (!entry) {
        callback(makeErrno('EBADF', 'bad file descriptor'));
        return;
      }
      callback(null, toNodeStat(entry.stat));
    },
    readdir(path: string, callback: (err: Error | null, entries?: string[]) => void): void {
      void fetchReaddir(path).then(
        (entries) => callback(null, [...entries]),
        (err) => callback(err instanceof Error ? err : makeErrno('EIO', String(err)))
      );
    },
    read(
      fd: number,
      buffer: Uint8Array,
      offset: number,
      length: number,
      position: number | null,
      callback: (err: Error | null, bytesRead?: number) => void
    ): void {
      const entry = openFDs.get(fd);
      if (!entry) {
        callback(makeErrno('EBADF', 'bad file descriptor'));
        return;
      }
      if (entry.stat.isDir) {
        callback(makeErrno('EISDIR', 'illegal operation on a directory'));
        return;
      }
      const load = entry.data ? Promise.resolve(entry.data) : fetchFileData(entry.path);
      void load.then(
        (bytes) => {
          entry.data = bytes;
          const start = position !== null && position !== undefined ? position : entry.pos;
          if (start >= bytes.length || length <= 0) {
            callback(null, 0);
            return;
          }
          const end = Math.min(bytes.length, start + length);
          const count = end - start;
          buffer.set(bytes.subarray(start, end), offset);
          if (position === null || position === undefined) {
            entry.pos = end;
          }
          callback(null, count);
        },
        (err) => callback(err instanceof Error ? err : makeErrno('EIO', String(err)))
      );
    },
    fsync(_fd: number, callback: (err: Error | null) => void): void {
      callback(null);
    },
    chmod(_path: string, _mode: number, callback: (err: Error | null) => void): void {
      callback(erofs());
    },
    chown(_path: string, _uid: number, _gid: number, callback: (err: Error | null) => void): void {
      callback(erofs());
    },
    fchmod(_fd: number, _mode: number, callback: (err: Error | null) => void): void {
      callback(erofs());
    },
    fchown(_fd: number, _uid: number, _gid: number, callback: (err: Error | null) => void): void {
      callback(erofs());
    },
    ftruncate(_fd: number, _length: number, callback: (err: Error | null) => void): void {
      callback(erofs());
    },
    lchown(_path: string, _uid: number, _gid: number, callback: (err: Error | null) => void): void {
      callback(erofs());
    },
    link(_path: string, _link: string, callback: (err: Error | null) => void): void {
      callback(erofs());
    },
    mkdir(_path: string, _perm: number, callback: (err: Error | null) => void): void {
      callback(erofs());
    },
    readlink(_path: string, callback: (err: Error | null) => void): void {
      callback(enosys());
    },
    rename(_from: string, _to: string, callback: (err: Error | null) => void): void {
      callback(erofs());
    },
    rmdir(_path: string, callback: (err: Error | null) => void): void {
      callback(erofs());
    },
    symlink(_path: string, _link: string, callback: (err: Error | null) => void): void {
      callback(erofs());
    },
    truncate(_path: string, _length: number, callback: (err: Error | null) => void): void {
      callback(erofs());
    },
    unlink(_path: string, callback: (err: Error | null) => void): void {
      callback(erofs());
    },
    utimes(_path: string, _atime: number, _mtime: number, callback: (err: Error | null) => void): void {
      callback(erofs());
    },
  };

  target.fs = fsShim;

  const prevProcess = (target.process as Record<string, unknown> | undefined) ?? {};
  target.process = {
    ...prevProcess,
    cwd: () => normalizedCwd,
    chdir: () => {
      throw erofs();
    },
  };

  target.path = {
    resolve: (...pathSegments: string[]) => resolveVirtualPosixPath(normalizedCwd, ...pathSegments),
  };
}
