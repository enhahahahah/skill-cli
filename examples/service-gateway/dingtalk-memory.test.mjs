import test from 'node:test';
import assert from 'node:assert/strict';
import { memoryOnly } from './dingtalk-memory.mjs';

test('constructor and refresh never call vendor disk cache methods', () => {
  class Vendor {
    constructor() { this.appId = 'fixture'; this.loadTokenCache(); }
    loadTokenCache() { throw new Error('disk read'); }
    saveTokenCache() { throw new Error('disk write'); }
    clearTokenCache() { throw new Error('disk delete'); }
    isTokenCacheValid(v) { return v.app_id === this.appId && v.expires_at > Date.now(); }
  }
  const Server = memoryOnly(Vendor), server = new Server();
  server.saveTokenCache('synthetic-token', 3600);
  assert.equal(server.tokenCacheData.access_token, 'synthetic-token');
  assert.ok(server.isTokenCacheValid(server.tokenCacheData));
  server.clearTokenCache();
  assert.equal(server.tokenCacheData, null);
});

import { mkdtempSync, writeFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { spawnSync } from 'node:child_process';

test('main suppresses vendor token diagnostics from import, construction and run without changing MCP stdout', t => {
  const dir = mkdtempSync(join(tmpdir(), 'skill-cli-dingtalk-review-'));
  t.after(() => rmSync(dir, {recursive: true, force: true}));
  const vendor = join(dir, 'vendor.mjs');
  writeFileSync(vendor, `console.error('minted-token-on-import');
    export class DingTalkMCPServer {
      constructor() { console.error('sensitive-record-on-construction'); }
      async run() { console.error('minted-token-on-run'); process.stdout.write('MCP-STDOUT-MARKER\\n'); }
    }`);
  const result = spawnSync(process.execPath, [fileURLToPath(new URL('./dingtalk-memory.mjs', import.meta.url)), vendor], {encoding:'utf8'});
  assert.equal(result.status, 0);
  assert.equal(result.stderr, '');
  assert.equal(result.stdout, 'MCP-STDOUT-MARKER\n');
});

test('main reports a fixed fatal message without vendor exception values', t => {
  const dir = mkdtempSync(join(tmpdir(), 'skill-cli-dingtalk-fatal-review-'));
  t.after(() => rmSync(dir, {recursive: true, force: true}));
  const vendor = join(dir, 'vendor.mjs');
  writeFileSync(vendor, `console.error('minted-token'); throw new Error('private-record');`);
  const result = spawnSync(process.execPath, [fileURLToPath(new URL('./dingtalk-memory.mjs', import.meta.url)), vendor], {encoding:'utf8'});
  assert.equal(result.status, 1);
  assert.equal(result.stdout, '');
  assert.equal(result.stderr, 'DingTalk MCP failed; inspect credentials, permissions and network on the trusted host.\n');
});
