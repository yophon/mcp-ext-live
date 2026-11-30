// Builds the demo host and starts the reference server with it.
// Usage (from ts/): npm run demo -- [extra live-demo flags]
// Needs Node, Go and FFmpeg on PATH. Then open http://127.0.0.1:8090/app/
import { spawnSync, spawn } from 'node:child_process';
import { fileURLToPath } from 'node:url';

const ts = fileURLToPath(new URL('..', import.meta.url));
const go = fileURLToPath(new URL('../../go', import.meta.url));
const dist = fileURLToPath(new URL('../apps/demo-host/dist', import.meta.url));

for (const [cmd, args] of [['go', ['version']], ['ffmpeg', ['-version']]]) {
  if (spawnSync(cmd, args, { stdio: 'ignore', shell: process.platform === 'win32' }).status !== 0) {
    console.error(`${cmd} not found on PATH`);
    process.exit(1);
  }
}
const build = spawnSync('npm', ['run', 'build'], { cwd: ts, stdio: 'inherit', shell: process.platform === 'win32' });
if (build.status !== 0) process.exit(build.status ?? 1);
console.log('\nDemo host: http://127.0.0.1:8090/app/\nDevice console: http://127.0.0.1:8090/device\n');
spawn('go', ['run', './cmd/live-demo', '-web', dist, ...process.argv.slice(2)], { cwd: go, stdio: 'inherit', shell: process.platform === 'win32' })
  .on('exit', (code) => process.exit(code ?? 0));
