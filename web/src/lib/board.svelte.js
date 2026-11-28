// What the dashboard's cards last read, kept where the summary at the top can
// see it. The cards still do their own fetching on their own timers; they
// write their latest answer here as well, so the summary is built from the
// same responses the cards show and costs no request of its own.
//
// Every source the summary depends on is listed, and each starts out pending.
// "Nothing needs you" is only true once every one of them has answered and
// none of them failed: a source that is still pending holds the summary at
// "checking", and one that failed is an item of its own, never a pass.
import { untrack } from 'svelte';

export const SOURCES = {
  overview: 'the server list',
  alerts: 'the alert thresholds',
  status: 'the system status',
  docker: 'the containers',
  ports: 'the open ports',
  processes: 'the processes',
  proxmox: 'Proxmox',
};

function fresh() {
  return {
    sources: Object.fromEntries(Object.keys(SOURCES).map((k) => [k, { state: 'pending', error: '', server: '' }])),
    overview: undefined,
    alerts: undefined,
    alertsServer: '',
    docker: undefined,
    dockerServer: '',
    // { configured: false } or { configured: true, endpoints: { name: { data } | { error } } }
    proxmox: undefined,
  };
}

export const board = $state(fresh());

// The dashboard is mounted again each time its tab is opened, and what the
// last visit read is not an answer to this one. Reset before the cards ask.
export function resetBoard() {
  untrack(() => Object.assign(board, fresh()));
}

// A per-server card calls this when it starts asking, so an answer for the
// server picked before does not stand in for the one picked now.
//
// The writes are untracked: the cards call these from inside their own
// effects, and reading board.sources there would make every card re-run
// whenever any other card reported.
export function pending(source, server = '') {
  untrack(() => (board.sources[source] = { state: 'pending', error: '', server }));
}

export function answered(source, server = '') {
  untrack(() => (board.sources[source] = { state: 'ok', error: '', server }));
}

export function failed(source, error, server = '') {
  untrack(() => (board.sources[source] = { state: 'error', error: error || 'no answer', server }));
}
