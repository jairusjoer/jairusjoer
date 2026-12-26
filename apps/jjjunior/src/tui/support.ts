/**
 * The dashboard needs raw-mode keyboard input; piped stdin (nx, CI, scripts) can't provide it.
 * Kept free of ink imports so tests can assert it without loading the UI.
 */
export const dashboardSupported = (stdin: { isTTY?: boolean; setRawMode?: unknown } = process.stdin) =>
  stdin.isTTY === true && typeof stdin.setRawMode === 'function';
