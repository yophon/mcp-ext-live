// Runs the TypeScript demo MCP server (official TS SDK) against a Go media
// endpoint started with: live-demo -mode media -internal-secret <secret> -web ts/apps/demo-host/dist
// Usage (from ts/, after npm run build): node scripts/ts-server.mjs [port] [mediaUrl] [secret]
import { RemoteMediaBackend, serveDemo } from '@yophon/mcp-ext-live-server';

const [port = '8091', media = 'http://127.0.0.1:8090', secret = 'dev-secret'] = process.argv.slice(2);
await serveDemo(new RemoteMediaBackend(media, secret), Number(port));
console.log(`TypeScript MCP server: http://127.0.0.1:${port}/mcp (media endpoint ${media})`);
