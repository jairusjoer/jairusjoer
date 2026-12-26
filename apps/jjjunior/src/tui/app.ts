import { Box, render, Static, Text, useApp, useInput } from 'ink';
import { createElement as h, useEffect, useState } from 'react';
import type { FunctionComponent, ReactNode } from 'react';
import type { AgentRunsService, RunStatus, RunView } from '../agent/runs.ts';
import { setLogSink } from '../lib/log.ts';
import { dashboardSupported } from './support.ts';

type Line = { id: number; stream: 'out' | 'err'; text: string };

const tone: Record<RunStatus, 'cyan' | 'green' | 'red' | 'yellow'> = {
  running: 'cyan',
  done: 'green',
  failed: 'red',
  timeout: 'yellow',
  aborted: 'yellow',
};
const glyph: Record<RunStatus, string> = { running: '●', done: '✔', failed: '✘', timeout: '⏱', aborted: '⏹' };

const mins = (view: RunView) => `${(((view.endedAt ?? Date.now()) - view.startedAt) / 60_000).toFixed(1)} min`;

/** The orchestrator's own lines, appended above the dashboard once and then left alone. */
const StaticLine = Static as unknown as FunctionComponent<{
  items: Line[];
  children: (item: Line, index: number) => ReactNode;
}>;
const History = ({ lines }: { lines: Line[] }) =>
  h(StaticLine, {
    items: lines,
    children: (line) => h(Text, { key: line.id, color: line.stream === 'err' ? 'red' : undefined }, line.text),
  });

const Row = ({ view, selected }: { view: RunView; selected: boolean }) =>
  h(
    Box,
    { key: view.id },
    h(Text, { color: selected ? 'whiteBright' : undefined }, selected ? '❯ ' : '  '),
    h(Text, { color: tone[view.status] }, glyph[view.status] + ' '),
    h(
      Text,
      { bold: selected },
      `${view.label.project.split('/').pop()}#${view.label.iid} ${view.label.phase} · ${view.label.detail}`,
    ),
    h(Text, { dimColor: true }, ` ${mins(view)}`),
    h(Text, { dimColor: true, wrap: 'truncate-end' }, ` ${view.lastLine}`),
  );

/** The selected run's output; offset scrolls up from the newest line. */
const Pane = ({ view, offset }: { view: RunView; offset: number }) => {
  const height = 12;
  const end = Math.max(0, view.lines.length - offset);
  const slice = view.lines.slice(Math.max(0, end - height), end);
  const scrolled = offset > 0 ? ` · ↑${offset}` : '';
  return h(
    Box,
    { flexDirection: 'column', borderStyle: 'round', marginTop: 1 },
    h(Text, { dimColor: true }, `${view.file} · ${view.status} · ${view.lines.length} lines${scrolled}`),
    ...slice.map((line, i) =>
      h(Text, { key: i, color: line.startsWith('[err] ') ? 'red' : undefined, wrap: 'truncate' }, line),
    ),
  );
};

const App = ({ runs, history }: { runs: AgentRunsService; history: Line[] }) => {
  const { exit } = useApp();
  const [, setTick] = useState(0);
  const [selected, setSelected] = useState(0);
  const [open, setOpen] = useState(false);
  const [offset, setOffset] = useState(0);
  const [help, setHelp] = useState(false);
  const refresh = () => setTick((t) => t + 1);

  useEffect(() => runs.subscribe(refresh), [runs]);

  useInput((input, key) => {
    if (key.ctrl && input === 'c') {
      exit();
      process.exit(130);
    }
    if (input === '?') return setHelp((v) => !v);
    const count = runs.list().length;
    if (key.upArrow || input === 'k') {
      if (open) setOffset((o) => o + 1);
      else setSelected((s) => Math.max(0, s - 1));
    }
    if (key.downArrow || input === 'j') {
      if (open) setOffset((o) => Math.max(0, o - 1));
      else setSelected((s) => Math.min(count - 1, s + 1));
    }
    if (input === ' ') {
      setOpen((v) => !v);
      setOffset(0);
    }
    if (key.escape) setOpen(false);
  });

  const list = runs.list();
  const view = list[Math.min(selected, list.length - 1)];
  const visible = list.slice(-10);
  return h(
    Box,
    { flexDirection: 'column' },
    h(History, { lines: history }),
    h(
      Box,
      { flexDirection: 'column', marginTop: 1 },
      list.length === 0
        ? h(Text, { dimColor: true }, '  no agent processes yet')
        : [
            ...visible.map((v) => h(Row, { key: v.id, view: v, selected: v === view && !open })),
            list.length > 10 ? h(Text, { key: 'more', dimColor: true }, `  …${list.length - 10} earlier runs`) : null,
          ],
    ),
    open && view ? h(Pane, { view, offset }) : null,
    h(
      Text,
      { dimColor: true },
      help
        ? '↑/↓ or j/k select · scroll in pane · space open/close logs · esc close · ? less · ctrl+c quit'
        : '↑/↓ select · space logs · ? help',
    ),
  );
};

/** Take over the terminal with the agent dashboard and route orchestrator log lines into it. */
export const startDashboard = (runs: AgentRunsService) => {
  if (!dashboardSupported()) return false;
  const history: Line[] = [];
  let seq = 0;
  setLogSink((stream, text) => {
    history.push({ id: seq++, stream, text });
    runs.ping();
  });
  render(h(App, { runs, history }), { exitOnCtrlC: false });
  return true;
};
