import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { go, leaveAnyway, nav, reportUnsaved, stay, unsaved } from './nav.svelte.js';

beforeEach(() => {
  history.replaceState(null, '', '#settings/thresholds');
  nav.hash = '#settings/thresholds';
  nav.asking = null;
  nav.sections = ['thresholds', 'servers'];
  nav.defaultSection = 'thresholds';
});

afterEach(() => {
  reportUnsaved('form:thresholds', 'thresholds', 'Thresholds', 0);
  reportUnsaved('card:thresholds', 'thresholds', 'Thresholds', 0);
});

describe('the leave guard', () => {
  // On a wide screen #settings opens the first section, so going there from
  // that section with edits in it is not leaving it.
  it('does not ask about going to where the section already is', () => {
    reportUnsaved('form:thresholds', 'thresholds', 'Thresholds', 2);
    go('#settings');
    expect(nav.asking).toBeNull();
  });

  it('asks about a hash that opens another section, or the list on a phone', () => {
    reportUnsaved('form:thresholds', 'thresholds', 'Thresholds', 2);
    go('#settings/servers');
    expect(nav.asking).toBe('#settings/servers');
    stay();
    nav.defaultSection = '';
    go('#settings');
    expect(nav.asking).toBe('#settings');
    stay();
  });

  // Leaving does not disarm the guard by itself: the section that held the
  // edits says when they are gone, by unmounting.
  it('keeps guarding until the section that had the edits clears them', () => {
    reportUnsaved('form:thresholds', 'thresholds', 'Thresholds', 1);
    go('#report');
    leaveAnyway();
    expect(unsaved.any).toBe(true);
    reportUnsaved('form:thresholds', 'thresholds', 'Thresholds', 0);
    expect(unsaved.any).toBe(false);
  });

  it('adds up every source, and one clearing does not hide another', () => {
    reportUnsaved('form:thresholds', 'thresholds', 'Thresholds', 2);
    reportUnsaved('card:thresholds', 'thresholds', 'Thresholds', 1);
    expect(unsaved.count).toBe(3);
    reportUnsaved('form:thresholds', 'thresholds', 'Thresholds', 0);
    expect(unsaved.count).toBe(1);
    reportUnsaved('card:thresholds', 'thresholds', 'Thresholds', -1);
    expect(unsaved.count).toBe(-1);
  });
});
