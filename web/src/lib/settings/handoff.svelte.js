// A trip from one section to another to fix something there, and back.
//
// The Chat section sends the person to Notifications to add the Telegram bot
// token the chat answers through; once a save of Telegram there goes
// through, they are brought back to Chat. Only that one trip exists, so this
// holds one.
//
//   from       the section to return to, and its title
//   to         the section the fix is made in
//   channel    the notification channel the fix is about
export const handoff = $state({ from: '', fromTitle: '', to: '', channel: '' });

export function startHandoff({ from, fromTitle, to, channel }) {
  handoff.from = from;
  handoff.fromTitle = fromTitle;
  handoff.to = to;
  handoff.channel = channel;
}

export function endHandoff() {
  handoff.from = '';
  handoff.fromTitle = '';
  handoff.to = '';
  handoff.channel = '';
}

// handoffInto is the trip into section `id`, or null.
export function handoffInto(id) {
  return handoff.to === id && handoff.from
    ? { from: handoff.from, fromTitle: handoff.fromTitle, channel: handoff.channel }
    : null;
}
