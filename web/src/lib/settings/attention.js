// The attention card at the top of the settings list, built only from what
// GET /api/config already says is wrong. Nothing here is a new judgment:
//
// - chat.problems is the list `config validate` reports and the chat refuses
//   to start on (config.ChatProblems), so each one means the chat will not
//   start, said in the server's own words.
// - transport_warning is serve's own warning that the token crosses the
//   network in the clear.
//
// An item links to the section that owns its config key, when that section
// exists on this screen; otherwise it is said without a link. A chat problem
// links to Chat whatever key it names: a missing bot token is fixed from
// there too, by a trip to Notifications that comes back.

export function attentionItems(config, sectionFor) {
  if (!config) return [];
  const items = [];
  const chat = config.chat;
  for (const [i, p] of (chat?.problems ?? []).entries()) {
    items.push({
      key: `chat:${i}`,
      title: chat.enabled ? "Chat won't start" : 'The chat settings have a problem',
      message: p.message,
      hint: p.hint || '',
      section: sectionFor('chat'),
    });
  }
  if (config.transport_warning) {
    items.push({
      key: 'transport',
      title: 'The token crosses the network in the clear',
      message: config.transport_warning,
      hint: '',
      section: null,
    });
  }
  return items;
}
