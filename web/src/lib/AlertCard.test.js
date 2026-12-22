import { cleanup, render, screen } from '@testing-library/svelte';
import { afterEach, expect, it, vi } from 'vitest';
import AlertCard from './AlertCard.svelte';
import { getAlerts } from './api.js';

vi.mock('./api.js', () => ({ getAlerts: vi.fn() }));

afterEach(cleanup);

// A reading straight off the collector has as many decimals as it likes; the
// card prints at most one, the way the rest of the dashboard does.
it('prints a reading to one decimal', async () => {
  getAlerts.mockResolvedValue({
    cpu: { status: 'ok', current: 23.456789, threshold: 90 },
    memory: { status: 'ok', current: 38.8, threshold: 85 },
    disks: [],
  });
  render(AlertCard, { server: '' });
  expect(await screen.findByText('23.5% of the 90% threshold')).toBeTruthy();
});

// The tab was called Config once, and the card went on naming that.
it('says where the thresholds are set', async () => {
  getAlerts.mockResolvedValue({
    cpu: { status: 'ok', current: 1, threshold: 90 },
    memory: { status: 'ok', current: 1, threshold: 85 },
    disks: [],
  });
  render(AlertCard, { server: '' });
  expect(await screen.findByText('against the thresholds in Settings')).toBeTruthy();
});
