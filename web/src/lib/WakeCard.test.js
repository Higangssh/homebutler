import { cleanup, fireEvent, render, screen } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import WakeCard from './WakeCard.svelte';
import { getWake, postWake } from './api.js';

vi.mock('./api.js', () => ({ getWake: vi.fn(), postWake: vi.fn() }));

const devices = [
  { name: 'nas-server', mac: 'AA:BB:CC:11:22:33' },
  { name: 'gaming-pc', mac: 'DD:EE:FF:44:55:66' },
];

async function show(props = {}) {
  getWake.mockResolvedValue(devices);
  render(WakeCard, props);
  await screen.findByText('gaming-pc');
}

beforeEach(() => vi.clearAllMocks());
afterEach(cleanup);

describe('the wake button', () => {
  // Without a token the wake route is not registered, and the button
  // answered "no such endpoint".
  it('is not offered when the dashboard cannot act', async () => {
    await show({ canAct: false });
    expect(screen.getByText('nas-server')).toBeTruthy();
    expect(screen.queryByRole('button', { name: /Wake/ })).toBeNull();
    // And it says why there is no button, rather than leaving it to be guessed.
    expect(screen.getByText(/Read-only: to wake a device here/)).toBeTruthy();
  });

  // A failed send used to replace the whole list with its error, taking every
  // other device's button with it until the page was reloaded.
  it('reports a failed send beside the list rather than instead of it', async () => {
    postWake.mockRejectedValue(new Error('no route to host'));
    await show({ canAct: true });
    await fireEvent.click(screen.getByRole('button', { name: 'Wake gaming-pc' }));
    await vi.waitFor(() => expect(screen.getByText('gaming-pc: no route to host')).toBeTruthy());
    expect(screen.getByRole('button', { name: 'Wake nas-server' })).toBeTruthy();
  });
});
