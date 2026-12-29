// What would need a shell, the same on macOS, Linux and Windows.
import { spawn, spawnSync } from 'node:child_process';
import { closeSync, mkdirSync, openSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { setTimeout as sleep } from 'node:timers/promises';

const bin = (name) => join('dist', process.platform === 'win32' ? `${name}.exe` : name);

function go(args, stdout = 'inherit') {
  // eslint-disable-next-line sonarjs/no-os-command-from-path -- the developer's own Go toolchain
  const result = spawnSync('go', args, { stdio: ['inherit', stdout, 'inherit'], encoding: 'utf8' });
  if (result.status !== 0) process.exit(result.status ?? 1);
  return result.stdout;
}

const exited = (child) =>
  new Promise((resolve) => child.on('error', () => resolve(1)).on('exit', (code) => resolve(code ?? 1)));

// On Windows, Nx starts this script on a console nobody sees, and since the
// TUI draws on its console itself, it would hang there unseen. Start-Process
// opens it in a window of its own instead: quitting it or closing that window
// ends this script, and with it the server.
function openTui(args) {
  if (process.platform !== 'win32') return spawn(bin('tui'), args, { stdio: 'inherit' });
  const quoted = args.map((a) => `'${a}'`).join(',');
  const list = quoted && ` -ArgumentList ${quoted}`;
  const command = `$p = Start-Process -FilePath '${bin('tui')}'${list} -PassThru; $p.Id; Wait-Process -Id $p.Id; exit $p.ExitCode`;
  // eslint-disable-next-line sonarjs/no-os-command-from-path -- PowerShell opens the TUI a window of its own
  return spawn('powershell', ['-NoProfile', '-Command', command], { stdio: 'ignore' });
}

// Stops the TUI: its window is the PowerShell child tree opened for it.
const stop = (tui, signal) =>
  process.platform === 'win32'
    ? // eslint-disable-next-line sonarjs/no-os-command-from-path -- taskkill ends the TUI's whole window process tree
      spawn('taskkill', ['/pid', `${tui.pid}`, '/T', '/F'], { stdio: 'ignore' })
    : tui.kill(signal);

// Runs the TUI against a server in the background, and stops the server with it.
async function serve(name, logFile, ...tuiArgs) {
  go(['build', '-o', 'dist/', `./${name}`, './tui']);
  const log = openSync(logFile, 'w');
  const server = spawn(bin(name), { stdio: ['ignore', 'inherit', log] });
  closeSync(log);
  const stopped = exited(server);

  await sleep(1000);
  if (server.exitCode !== null) {
    process.stderr.write(readFileSync(logFile));
    process.exit(1);
  }

  const tui = openTui(tuiArgs);
  for (const signal of ['SIGINT', 'SIGTERM', 'SIGHUP']) process.on(signal, () => stop(tui, signal));
  process.exitCode = await exited(tui);
  server.kill();
  await stopped;
}

mkdirSync('dist', { recursive: true });
switch (process.argv[2]) {
  case 'dev':
    await serve('mock', 'dist/mock.log', '-socket', 'dist/mock.sock');
    break;
  case 'preview':
    await serve('server', 'dist/preview.log');
    break;
  case 'test': {
    go(['test', '-coverprofile=dist/coverage.out', './...']);
    const total = go(['tool', 'cover', '-func=dist/coverage.out'], 'pipe').trim().split('\n').at(-1);
    console.log(total);
    if (parseFloat(total.split(/\s+/).at(-1)) < 90) process.exitCode = 1;
    break;
  }
  default:
    console.error('usage: node scripts.mjs dev|preview|test');
    process.exitCode = 2;
}
