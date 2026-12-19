// What the Backup tab is doing, kept outside the card.
//
// A backup, drill or restore runs for minutes, and switching tabs unmounts the
// card. Held in the card, the busy state went with it: coming back showed the
// buttons enabled while the first request was still running, and a second
// click sent a second one. The server refuses that now (one backup job at a
// time), but the page should not offer it. Kept here, the state survives the
// card, and `finished` tells whichever card is mounted to read the list again.
const initial = () => ({
  busy: '',
  error: null,
  created: null,
  restored: null,
  drill: null,
  finished: 0,
});

export const job = $state(initial());

// Tests start each card from a page that has run nothing.
export function resetBackupJob() {
  Object.assign(job, initial());
}
