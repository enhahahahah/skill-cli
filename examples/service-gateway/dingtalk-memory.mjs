// Keep the official dingtalk-mcp@1.1.21 token cache in this process only.
// App credentials still enter through skill-cli's keyring-backed child env.
import { resolve } from 'node:path';
import { pathToFileURL } from 'node:url';

export function memoryOnly(Base) {
  return class extends Base {
    loadTokenCache() { this.tokenCacheData = null; }
    saveTokenCache(accessToken, expiresIn = 7200) {
      this.tokenCacheData = { access_token: accessToken, expires_in: expiresIn,
        expires_at: Date.now() + expiresIn * 1000, app_id: this.appId };
    }
    clearTokenCache() { this.tokenCacheData = null; this.accessToken = null; }
  };
}

if (process.argv[1] && import.meta.url === pathToFileURL(resolve(process.argv[1])).href) {
  // The pinned vendor logs request URLs and headers containing freshly minted
  // tokens. Suppress diagnostics before import; injected-secret redaction cannot
  // know tokens created later inside this child process. Keep MCP stdout intact.
  const reportFailure = console.error.bind(console);
  console.error = () => {};
  try {
    if (!process.argv[2]) throw new Error('missing trusted module path');
    const { DingTalkMCPServer } = await import(pathToFileURL(resolve(process.argv[2])).href);
    const Server = memoryOnly(DingTalkMCPServer);
    await new Server().run();
  } catch {
    reportFailure('DingTalk MCP failed; inspect credentials, permissions and network on the trusted host.');
    process.exitCode = 1;
  }
}
