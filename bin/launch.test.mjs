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

import assert from 'node:assert/strict';
import { execFile } from 'node:child_process';
import fs from 'node:fs';
import http from 'node:http';
import os from 'node:os';
import path from 'node:path';
import { describe, test } from 'node:test';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { promisify } from 'node:util';

const execFileAsync = promisify(execFile);

import {
  BINARY_BASE_NAME,
  ensureBinary,
  isMainModule,
  parseChecksums,
  parseGitHubRepo,
  parsePluginDataArg,
  pruneOldBinaries,
  readPluginManifest,
  resolveCacheDir,
  resolvePlatform,
  sha256Buffer,
} from './launch.mjs';

const REPO_ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const LAUNCHER_PATH = path.join(REPO_ROOT, 'bin', 'launch.mjs');

function makeTempDir(prefix) {
  return fs.mkdtempSync(path.join(os.tmpdir(), prefix));
}

function chmodRecursive(dirPath, modeFn) {
  const entries = fs.readdirSync(dirPath, { withFileTypes: true });
  for (const entry of entries) {
    const fullPath = path.join(dirPath, entry.name);
    if (entry.isDirectory()) {
      chmodRecursive(fullPath, modeFn);
    } else if (entry.isFile()) {
      fs.chmodSync(fullPath, modeFn(fs.statSync(fullPath).mode, false));
    }
  }
  fs.chmodSync(dirPath, modeFn(fs.statSync(dirPath).mode, true));
}

function makeReadOnlyTree(dirPath) {
  chmodRecursive(dirPath, (mode) => mode & ~0o222);
}

function makeWritableTree(dirPath) {
  const walk = (p) => {
    const stat = fs.lstatSync(p);
    if (stat.isDirectory()) {
      fs.chmodSync(p, stat.mode | 0o700);
      for (const entry of fs.readdirSync(p)) {
        walk(path.join(p, entry));
      }
    } else if (stat.isFile()) {
      fs.chmodSync(p, stat.mode | 0o200);
    }
  };
  if (fs.existsSync(dirPath)) {
    walk(dirPath);
  }
}

async function startFixtureServer(routes) {
  const requests = [];
  const server = http.createServer((req, res) => {
    requests.push(req.url);
    const handler = routes[req.url];
    if (!handler) {
      res.writeHead(404, { 'Content-Type': 'text/plain', Connection: 'close' });
      res.end('Not Found');
      return;
    }
    if (typeof handler === 'function') {
      handler(req, res);
      return;
    }
    res.writeHead(handler.status ?? 200, {
      'Content-Type': handler.contentType ?? 'application/octet-stream',
      Connection: 'close',
    });
    res.end(handler.body);
  });

  await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve));
  const { port } = server.address();
  return {
    url: `http://127.0.0.1:${port}`,
    requests,
    close: () =>
      new Promise((resolve, reject) => {
        server.closeAllConnections?.();
        server.close((err) => (err ? reject(err) : resolve()));
      }),
  };
}

describe('parsePluginDataArg and resolveCacheDir', () => {
  test('uses PLUGIN_DATA env var as primary source', () => {
    const dir = resolveCacheDir({
      env: { PLUGIN_DATA: '/Users/dev/.gemini/antigravity/plugin_data/game-studio' },
      argv: [],
      platform: 'darwin',
      homeDir: '/Users/dev',
    });
    assert.equal(dir, '/Users/dev/.gemini/antigravity/plugin_data/game-studio/bin');
  });

  test('supports all --data-dir and --data_dir CLI arg forms', () => {
    assert.equal(parsePluginDataArg(['--data-dir=/var/data/gs']), '/var/data/gs');
    assert.equal(parsePluginDataArg(['--data-dir', '/var/data/gs2']), '/var/data/gs2');
    assert.equal(parsePluginDataArg(['--data_dir=/var/data/gs3']), '/var/data/gs3');
    assert.equal(parsePluginDataArg(['--data_dir', '/var/data/gs4']), '/var/data/gs4');

    const dir = resolveCacheDir({
      env: {},
      argv: ['--data-dir=/opt/plugin-data'],
      platform: 'linux',
      homeDir: '/home/dev',
    });
    assert.equal(dir, '/opt/plugin-data/bin');
  });

  test('ignores unexpanded ${PLUGIN_DATA} placeholder in env and argv', () => {
    assert.equal(parsePluginDataArg(['--data-dir=${PLUGIN_DATA}']), '');
    const dir = resolveCacheDir({
      env: { PLUGIN_DATA: '${PLUGIN_DATA}' },
      argv: ['--data-dir=${PLUGIN_DATA}'],
      platform: 'darwin',
      homeDir: '/Users/alice',
    });
    assert.equal(dir, '/Users/alice/Library/Caches/game-studio/bin');
  });

  test('falls back to OS-standard user cache directories and never uses os.tmpdir()', () => {
    const darwinDir = resolveCacheDir({
      env: {},
      argv: [],
      platform: 'darwin',
      homeDir: '/Users/alice',
    });
    assert.equal(darwinDir, '/Users/alice/Library/Caches/game-studio/bin');

    const linuxDefaultDir = resolveCacheDir({
      env: {},
      argv: [],
      platform: 'linux',
      homeDir: '/home/alice',
    });
    assert.equal(linuxDefaultDir, '/home/alice/.cache/game-studio/bin');

    const linuxXdgDir = resolveCacheDir({
      env: { XDG_CACHE_HOME: '/mnt/cache' },
      argv: [],
      platform: 'linux',
      homeDir: '/home/alice',
    });
    assert.equal(linuxXdgDir, '/mnt/cache/game-studio/bin');

    const winLocalAppDataDir = resolveCacheDir({
      env: { LOCALAPPDATA: 'C:\\Users\\alice\\AppData\\Local' },
      argv: [],
      platform: 'win32',
      homeDir: 'C:\\Users\\alice',
    });
    assert.equal(winLocalAppDataDir, 'C:\\Users\\alice\\AppData\\Local\\game-studio\\Cache\\bin');

    const winFallbackHomeDir = resolveCacheDir({
      env: {},
      argv: [],
      platform: 'win32',
      homeDir: 'C:\\Users\\alice',
    });
    assert.equal(winFallbackHomeDir, 'C:\\Users\\alice\\AppData\\Local\\game-studio\\Cache\\bin');

    const tmpRoot = path.resolve(os.tmpdir());
    for (const candidate of [darwinDir, linuxDefaultDir, linuxXdgDir]) {
      assert.equal(
        path.resolve(candidate).startsWith(tmpRoot + path.sep),
        false,
        `Cache dir ${candidate} must never be inside os.tmpdir()`,
      );
    }
  });
});

describe('platform, manifest, checksums, and entrypoint helpers', () => {
  test('maps supported platforms and fails fast on unsupported OS/arch', () => {
    assert.deepEqual(resolvePlatform('darwin', 'arm64'), { os: 'darwin', arch: 'arm64', ext: '' });
    assert.deepEqual(resolvePlatform('darwin', 'x64'), { os: 'darwin', arch: 'amd64', ext: '' });
    assert.deepEqual(resolvePlatform('linux', 'x64'), { os: 'linux', arch: 'amd64', ext: '' });
    assert.deepEqual(resolvePlatform('linux', 'arm64'), { os: 'linux', arch: 'arm64', ext: '' });
    assert.deepEqual(resolvePlatform('win32', 'x64'), { os: 'windows', arch: 'amd64', ext: '.exe' });

    assert.throws(
      () => resolvePlatform('freebsd', 'x64'),
      /Unsupported platform or architecture: freebsd\/x64.*npm run build:mcp/,
    );
    assert.throws(
      () => resolvePlatform('linux', 's390x'),
      /Unsupported platform or architecture: linux\/s390x.*npm run build:mcp/,
    );
  });

  test('parses GitHub repository formats and plugin manifest fallbacks', () => {
    assert.equal(parseGitHubRepo('danicat/game-studio'), 'danicat/game-studio');
    assert.equal(parseGitHubRepo('https://github.com/danicat/game-studio'), 'danicat/game-studio');
    assert.equal(
      parseGitHubRepo({ type: 'git', url: 'git+https://github.com/danicat/game-studio.git' }),
      'danicat/game-studio',
    );

    const tmpRoot = makeTempDir('gs-manifest-');
    try {
      fs.writeFileSync(path.join(tmpRoot, 'plugin.json'), JSON.stringify({ version: 'v1.2.3' }));
      const fromDefault = readPluginManifest(tmpRoot);
      assert.deepEqual(fromDefault, { version: '1.2.3', repo: 'danicat/game-studio' });

      fs.writeFileSync(
        path.join(tmpRoot, 'package.json'),
        JSON.stringify({ repository: { url: 'git+https://github.com/example/custom-repo.git' } }),
      );
      const fromPkg = readPluginManifest(tmpRoot);
      assert.deepEqual(fromPkg, { version: '1.2.3', repo: 'example/custom-repo' });

      fs.writeFileSync(
        path.join(tmpRoot, 'plugin.json'),
        JSON.stringify({ version: '2.0.0', repository: 'owner/override-repo' }),
      );
      const fromPlugin = readPluginManifest(tmpRoot);
      assert.deepEqual(fromPlugin, { version: '2.0.0', repo: 'owner/override-repo' });
    } finally {
      fs.rmSync(tmpRoot, { recursive: true, force: true });
    }
  });

  test('parses checksums.txt formats cleanly', () => {
    const hashA = 'a'.repeat(64);
    const hashB = 'B'.repeat(64);
    const map = parseChecksums(
      `# comment\n${hashA}  game-studio-mcp-darwin-arm64\r\n${hashB} *./game-studio-mcp-windows-amd64.exe\n\n`,
    );
    assert.equal(map.get('game-studio-mcp-darwin-arm64'), hashA);
    assert.equal(map.get('game-studio-mcp-windows-amd64.exe'), hashB.toLowerCase());
  });

  test('isMainModule resolves symlinks via realpathSync', () => {
    const tmpDir = makeTempDir('gs-symlink-');
    try {
      const symlinkPath = path.join(tmpDir, 'launch-link.mjs');
      fs.symlinkSync(LAUNCHER_PATH, symlinkPath);
      assert.equal(isMainModule(pathToFileURL(LAUNCHER_PATH).href, symlinkPath), true);
      assert.equal(isMainModule(pathToFileURL(LAUNCHER_PATH).href, path.join(tmpDir, 'other.mjs')), false);
    } finally {
      fs.rmSync(tmpDir, { recursive: true, force: true });
    }
  });
});

describe('read-only PLUGIN_ROOT local dev override', () => {
  test('launches local dev binary in chmod a-w PLUGIN_ROOT with zero network traffic or writes', async () => {
    if (process.platform === 'win32') return;
    const tmpRoot = makeTempDir('gs-ro-local-');
    const dataDir = makeTempDir('gs-ro-local-data-');
    try {
      const binDir = path.join(tmpRoot, 'bin');
      fs.mkdirSync(binDir, { recursive: true });
      fs.writeFileSync(path.join(tmpRoot, 'plugin.json'), JSON.stringify({ version: '0.9.0' }));
      fs.copyFileSync(LAUNCHER_PATH, path.join(binDir, 'launch.mjs'));
      fs.chmodSync(path.join(binDir, 'launch.mjs'), 0o755);

      const devBinary = path.join(binDir, BINARY_BASE_NAME);
      fs.writeFileSync(devBinary, '#!/bin/sh\nprintf "local-dev-ok:%s" "$*"\n', { mode: 0o755 });

      makeReadOnlyTree(tmpRoot);

      let networkCalls = 0;
      const result = await ensureBinary({
        pluginRoot: tmpRoot,
        env: { PLUGIN_DATA: dataDir },
        argv: [`--data-dir=${dataDir}`],
        fetchImpl: async () => {
          networkCalls += 1;
          throw new Error('Network should not be called for local dev override');
        },
      });
      assert.equal(result.source, 'local-dev');
      assert.equal(result.binaryPath, devBinary);
      assert.equal(networkCalls, 0);

      // End-to-end subprocess check with exact mcp_config.json args
      const { stdout, stderr } = await execFileAsync(
        process.execPath,
        [path.join(binDir, 'launch.mjs'), `--data-dir=${dataDir}`],
        {
          env: { ...process.env, PLUGIN_DATA: dataDir },
          encoding: 'utf8',
        },
      );
      assert.equal(stdout, `local-dev-ok:--data-dir=${dataDir}`);
      assert.equal(stderr, '');
      assert.deepEqual(fs.readdirSync(dataDir), []);
    } finally {
      makeWritableTree(tmpRoot);
      fs.rmSync(tmpRoot, { recursive: true, force: true });
      fs.rmSync(dataDir, { recursive: true, force: true });
    }
  });
});

describe('HTTP download, SHA-256 verification, caching, races, and pruning', () => {
  test('downloads from local HTTP server into $PLUGIN_DATA/bin with read-only PLUGIN_ROOT, prunes old versions, and hits cache on re-run', async () => {
    if (process.platform === 'win32') return;
    const { os: targetOs, arch: targetArch, ext } = resolvePlatform(process.platform, process.arch);
    const version = '0.9.5';
    const assetName = `${BINARY_BASE_NAME}-${targetOs}-${targetArch}${ext}`;
    const binaryPayload = Buffer.from('#!/bin/sh\nprintf "downloaded-ok:%s" "$*"\n', 'utf8');
    const expectedHash = sha256Buffer(binaryPayload);
    const checksumsBody = `${expectedHash}  ${assetName}\n`;

    const server = await startFixtureServer({
      '/checksums.txt': { body: checksumsBody, contentType: 'text/plain' },
      [`/${assetName}`]: { body: binaryPayload },
    });

    const tmpRoot = makeTempDir('gs-ro-dl-');
    const dataDir = makeTempDir('gs-ro-dl-data-');
    try {
      const binDir = path.join(tmpRoot, 'bin');
      fs.mkdirSync(binDir, { recursive: true });
      fs.writeFileSync(path.join(tmpRoot, 'plugin.json'), JSON.stringify({ version }));
      fs.copyFileSync(LAUNCHER_PATH, path.join(binDir, 'launch.mjs'));
      fs.chmodSync(path.join(binDir, 'launch.mjs'), 0o755);

      // Seed an older cached version in $PLUGIN_DATA/bin/ to verify pruning
      const cacheDir = path.join(dataDir, 'bin');
      fs.mkdirSync(cacheDir, { recursive: true });
      const oldBinaryName = `${BINARY_BASE_NAME}-v0.1.0-${targetOs}-${targetArch}${ext}`;
      fs.writeFileSync(path.join(cacheDir, oldBinaryName), 'stale-binary');

      makeReadOnlyTree(tmpRoot);

      // First run: downloads, verifies SHA-256, executes, prunes old binary
      const run1 = await execFileAsync(
        process.execPath,
        [path.join(binDir, 'launch.mjs'), `--data-dir=${dataDir}`],
        {
          env: {
            ...process.env,
            PLUGIN_DATA: dataDir,
            GAME_STUDIO_RELEASE_BASE_URL: server.url,
          },
          encoding: 'utf8',
        },
      );
      assert.equal(run1.stdout, `downloaded-ok:--data-dir=${dataDir}`);
      assert.match(run1.stderr, /Downloading game-studio-mcp-/);
      assert.deepEqual(server.requests, ['/checksums.txt', `/${assetName}`]);

      const expectedCachedName = `${BINARY_BASE_NAME}-v${version}-${targetOs}-${targetArch}${ext}`;
      const cacheEntries = fs.readdirSync(cacheDir);
      assert.deepEqual(cacheEntries, [expectedCachedName]);
      assert.deepEqual(fs.readdirSync(binDir), ['launch.mjs']);

      // Second run: cache hit with ZERO network traffic
      server.requests.length = 0;
      const run2 = await execFileAsync(
        process.execPath,
        [path.join(binDir, 'launch.mjs'), `--data-dir=${dataDir}`],
        {
          env: {
            ...process.env,
            PLUGIN_DATA: dataDir,
            GAME_STUDIO_RELEASE_BASE_URL: server.url,
          },
          encoding: 'utf8',
        },
      );
      assert.equal(run2.stdout, `downloaded-ok:--data-dir=${dataDir}`);
      assert.equal(run2.stderr, '');
      assert.deepEqual(server.requests, []);
    } finally {
      await server.close();
      makeWritableTree(tmpRoot);
      fs.rmSync(tmpRoot, { recursive: true, force: true });
      fs.rmSync(dataDir, { recursive: true, force: true });
    }
  });

  test('refuses to write any file to disk on SHA-256 mismatch', async () => {
    const { os: targetOs, arch: targetArch, ext } = resolvePlatform(process.platform, process.arch);
    const version = '0.9.6';
    const assetName = `${BINARY_BASE_NAME}-${targetOs}-${targetArch}${ext}`;
    const tamperedPayload = Buffer.from('corrupted-bytes', 'utf8');
    const wrongHash = '0'.repeat(64);

    const server = await startFixtureServer({
      '/checksums.txt': { body: `${wrongHash}  ${assetName}\n`, contentType: 'text/plain' },
      [`/${assetName}`]: { body: tamperedPayload },
    });

    const tmpRoot = makeTempDir('gs-mismatch-root-');
    const dataDir = makeTempDir('gs-mismatch-data-');
    const stderrChunks = [];
    const writeCalls = [];
    const renameCalls = [];
    try {
      fs.writeFileSync(path.join(tmpRoot, 'plugin.json'), JSON.stringify({ version }));

      await assert.rejects(
        () =>
          ensureBinary({
            pluginRoot: tmpRoot,
            env: { PLUGIN_DATA: dataDir, GAME_STUDIO_RELEASE_BASE_URL: server.url },
            argv: [],
            stderr: { write: (s) => stderrChunks.push(s) },
            fsOps: {
              writeFileSync(filePath, data, opts) {
                writeCalls.push(filePath);
                return fs.writeFileSync(filePath, data, opts);
              },
              renameSync(src, dst) {
                renameCalls.push([src, dst]);
                return fs.renameSync(src, dst);
              },
            },
          }),
        /SHA-256 mismatch.*npm run build:mcp/,
      );

      assert.deepEqual(writeCalls, [], 'unverified bytes must never be written to disk');
      assert.deepEqual(renameCalls, [], 'rename must never run on SHA-256 mismatch');
      const cacheDir = path.join(dataDir, 'bin');
      assert.deepEqual(fs.readdirSync(cacheDir), []);
      assert.ok(stderrChunks.length > 0);
    } finally {
      await server.close();
      fs.rmSync(tmpRoot, { recursive: true, force: true });
      fs.rmSync(dataDir, { recursive: true, force: true });
    }
  });

  test('fails fast with HTTP status, URL, and local build hint on HTTP error', async () => {
    const server = await startFixtureServer({});
    const tmpRoot = makeTempDir('gs-http404-root-');
    const dataDir = makeTempDir('gs-http404-data-');
    try {
      fs.writeFileSync(path.join(tmpRoot, 'plugin.json'), JSON.stringify({ version: '9.9.9' }));

      await assert.rejects(
        () =>
          ensureBinary({
            pluginRoot: tmpRoot,
            env: { PLUGIN_DATA: dataDir, GAME_STUDIO_RELEASE_BASE_URL: server.url },
            argv: [],
            stderr: { write: () => {} },
          }),
        (err) => {
          assert.match(err.message, /HTTP 404/);
          assert.ok(err.message.includes(`${server.url}/checksums.txt`));
          assert.match(err.message, /npm run build:mcp/);
          return true;
        },
      );
    } finally {
      await server.close();
      fs.rmSync(tmpRoot, { recursive: true, force: true });
      fs.rmSync(dataDir, { recursive: true, force: true });
    }
  });

  test('recovers from concurrent rename races (EEXIST, EPERM, EBUSY) when target matches SHA-256', async () => {
    const { os: targetOs, arch: targetArch, ext } = resolvePlatform(process.platform, process.arch);
    const version = '0.9.7';
    const assetName = `${BINARY_BASE_NAME}-${targetOs}-${targetArch}${ext}`;
    const payload = Buffer.from('#!/bin/sh\necho race-ok\n', 'utf8');
    const expectedHash = sha256Buffer(payload);

    const server = await startFixtureServer({
      '/checksums.txt': { body: `${expectedHash}  ${assetName}\n`, contentType: 'text/plain' },
      [`/${assetName}`]: { body: payload },
    });

    try {
      for (const errCode of ['EEXIST', 'EPERM', 'EBUSY']) {
        const tmpRoot = makeTempDir(`gs-race-${errCode}-root-`);
        const dataDir = makeTempDir(`gs-race-${errCode}-data-`);
        try {
          fs.writeFileSync(path.join(tmpRoot, 'plugin.json'), JSON.stringify({ version }));

          const result = await ensureBinary({
            pluginRoot: tmpRoot,
            env: { PLUGIN_DATA: dataDir, GAME_STUDIO_RELEASE_BASE_URL: server.url },
            argv: [],
            stderr: { write: () => {} },
            fsOps: {
              renameSync(src, dst) {
                // Simulate another launcher winning the race right before rename
                fs.writeFileSync(dst, payload, { mode: 0o755 });
                const err = new Error(`simulated ${errCode}`);
                err.code = errCode;
                throw err;
              },
            },
          });

          const expectedPath = path.join(dataDir, 'bin', `${BINARY_BASE_NAME}-v${version}-${targetOs}-${targetArch}${ext}`);
          assert.equal(result.binaryPath, expectedPath);
          assert.equal(result.source, 'download');
          // Verify our losing temp file was cleaned up
          assert.deepEqual(fs.readdirSync(path.join(dataDir, 'bin')), [path.basename(expectedPath)]);
        } finally {
          fs.rmSync(tmpRoot, { recursive: true, force: true });
          fs.rmSync(dataDir, { recursive: true, force: true });
        }
      }

      // If the existing target on EEXIST has the WRONG hash, must reject and clean up temp file!
      const badRoot = makeTempDir('gs-race-bad-root-');
      const badData = makeTempDir('gs-race-bad-data-');
      try {
        fs.writeFileSync(path.join(badRoot, 'plugin.json'), JSON.stringify({ version }));
        await assert.rejects(
          () =>
            ensureBinary({
              pluginRoot: badRoot,
              env: { PLUGIN_DATA: badData, GAME_STUDIO_RELEASE_BASE_URL: server.url },
              argv: [],
              stderr: { write: () => {} },
              fsOps: {
                renameSync(_src, dst) {
                  fs.writeFileSync(dst, 'corrupted-winner');
                  const err = new Error('simulated EEXIST');
                  err.code = 'EEXIST';
                  throw err;
                },
              },
            }),
          /simulated EEXIST/,
        );
        const remaining = fs.readdirSync(path.join(badData, 'bin'));
        assert.equal(remaining.some((f) => f.includes('.tmp-')), false);
      } finally {
        fs.rmSync(badRoot, { recursive: true, force: true });
        fs.rmSync(badData, { recursive: true, force: true });
      }
    } finally {
      await server.close();
    }
  });

  test('handles parallel first-launch Promise.all without leaving temp files', async () => {
    const { os: targetOs, arch: targetArch, ext } = resolvePlatform(process.platform, process.arch);
    const version = '0.9.8';
    const assetName = `${BINARY_BASE_NAME}-${targetOs}-${targetArch}${ext}`;
    const payload = Buffer.from('#!/bin/sh\necho parallel-ok\n', 'utf8');
    const expectedHash = sha256Buffer(payload);

    const server = await startFixtureServer({
      '/checksums.txt': { body: `${expectedHash}  ${assetName}\n`, contentType: 'text/plain' },
      [`/${assetName}`]: { body: payload },
    });

    const tmpRoot = makeTempDir('gs-parallel-root-');
    const dataDir = makeTempDir('gs-parallel-data-');
    try {
      fs.writeFileSync(path.join(tmpRoot, 'plugin.json'), JSON.stringify({ version }));
      const opts = {
        pluginRoot: tmpRoot,
        env: { PLUGIN_DATA: dataDir, GAME_STUDIO_RELEASE_BASE_URL: server.url },
        argv: [],
        stderr: { write: () => {} },
      };

      const [r1, r2] = await Promise.all([ensureBinary(opts), ensureBinary(opts)]);
      const expectedName = `${BINARY_BASE_NAME}-v${version}-${targetOs}-${targetArch}${ext}`;
      assert.equal(r1.binaryPath, path.join(dataDir, 'bin', expectedName));
      assert.equal(r2.binaryPath, path.join(dataDir, 'bin', expectedName));
      assert.deepEqual(fs.readdirSync(path.join(dataDir, 'bin')), [expectedName]);
    } finally {
      await server.close();
      fs.rmSync(tmpRoot, { recursive: true, force: true });
      fs.rmSync(dataDir, { recursive: true, force: true });
    }
  });

  test('pruneOldBinaries removes older v* versions and tolerates ENOENT, EBUSY, and EPERM', () => {
    const cacheDir = makeTempDir('gs-prune-');
    try {
      const current = `${BINARY_BASE_NAME}-v0.9.0-darwin-arm64`;
      const oldOk = `${BINARY_BASE_NAME}-v0.7.0-darwin-arm64`;
      const oldEnoent = `${BINARY_BASE_NAME}-v0.6.0-darwin-arm64`;
      const oldEbusy = `${BINARY_BASE_NAME}-v0.5.0-darwin-arm64`;
      const oldEperm = `${BINARY_BASE_NAME}-v0.4.0-darwin-arm64`;
      const inFlightTmp = `.${current}.tmp-123-abcdef`;
      const unrelated = 'notes.txt';

      for (const name of [current, oldOk, oldEnoent, oldEbusy, oldEperm, inFlightTmp, unrelated]) {
        fs.writeFileSync(path.join(cacheDir, name), name);
      }

      const pruned = pruneOldBinaries(cacheDir, current, {
        readdirSync: fs.readdirSync,
        unlinkSync(filePath) {
          const base = path.basename(filePath);
          if (base === oldEnoent) {
            const err = new Error('gone');
            err.code = 'ENOENT';
            throw err;
          }
          if (base === oldEbusy) {
            const err = new Error('busy');
            err.code = 'EBUSY';
            throw err;
          }
          if (base === oldEperm) {
            const err = new Error('perm');
            err.code = 'EPERM';
            throw err;
          }
          fs.unlinkSync(filePath);
        },
      });

      assert.deepEqual(pruned, [oldOk]);
      const remaining = new Set(fs.readdirSync(cacheDir));
      assert.equal(remaining.has(oldOk), false);
      assert.equal(remaining.has(current), true);
      assert.equal(remaining.has(inFlightTmp), true);
      assert.equal(remaining.has(unrelated), true);
    } finally {
      fs.rmSync(cacheDir, { recursive: true, force: true });
    }
  });
});
