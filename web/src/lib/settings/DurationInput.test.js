import { cleanup, fireEvent, render } from '@testing-library/svelte';
import { afterEach, describe, expect, it } from 'vitest';
import { flushSync } from 'svelte';
import Harness from './DurationHarness.test.svelte';

afterEach(cleanup);

describe('DurationInput', () => {
  // Every keystroke is a value. Re-reading it into the box turned the 60 on
  // the way to 605 seconds into "1 min" under the cursor.
  it('leaves the box alone while it is being typed in', async () => {
    const { container } = render(Harness, { value: '5s' });
    const input = container.querySelector('input');
    await fireEvent.focus(input);
    for (const text of ['6', '60', '605']) {
      input.value = text;
      await fireEvent.input(input);
      flushSync();
      expect(input.value).toBe(text);
      expect(container.querySelector('[aria-checked="true"]').textContent.trim()).toBe('sec');
    }
    expect(container.querySelector('output').textContent).toBe('605s');

    // Away from the box, it shows the value in the unit it fits.
    await fireEvent.blur(input);
    flushSync();
    expect(input.value).toBe('605');
  });

  it('shows a whole number of a larger unit once the box is left', async () => {
    const { container } = render(Harness, { value: '5s' });
    const input = container.querySelector('input');
    await fireEvent.focus(input);
    input.value = '900';
    await fireEvent.input(input);
    await fireEvent.blur(input);
    flushSync();
    expect(input.value).toBe('15');
    expect(container.querySelector('[aria-checked="true"]').textContent.trim()).toBe('min');
  });
});
