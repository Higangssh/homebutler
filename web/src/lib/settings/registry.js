// The settings sections, in the order the list shows them.
//
// How to add a section
// --------------------
// 1. Write sections/<Name>.svelte. It receives two props:
//      section  this entry
//      ctx      { config, editable, reload(), saved(id, result) }
//    `ctx.config` is GET /api/config, kept current by the shell. Use
//    SectionForm (form.svelte.js) for the editing state; it keeps its own
//    revision with the values it read, so a save never pairs an old view of
//    the file with a newer revision:
//
//      const form = new SectionForm({
//        id: section.id, ctx,
//        values: (config) => ({ 'watch.notify.cooldown': config.watch.notify.cooldown, ... }),
//        send: (changes, { revision, confirm }) => saveWatch(revision, bodyFrom(changes), confirm),
//        typed: (changes, reasons) => null,  // or ConfirmByName props for the type-to-confirm tier
//      });
//
//    and lay the section out as
//
//      <ResultBanner {section} result={form.result} ondismiss={() => form.dismissResult()} />
//      <form onsubmit={(e) => { e.preventDefault(); form.save(); }}>
//        <div class="block"><Field {form} name="watch.notify.cooldown" label="Don't repeat a message within"
//               readonly={!ctx.editable} display="5 min">{#snippet children(id)}…control…{/snippet}</Field></div>
//        <SaveDock {form} section={section.id} title={section.title} note="Watch picks them up when it next starts." />
//      </form>
//      <SectionConfirm {form} plain={{ cancelLabel: "Don't add", confirmLabel: 'Add them' }} />
//
//    The form's value keys are config keys, so a refusal such as
//    "watch.notify.cooldown: ..." lands beside that field by itself; for list
//    items, form.errorFor('alerts.rules[disk-full]') gives the refusal that
//    names that item. A key only in the draft (a new item, a write-only
//    api_key) counts as a change; base is re-read from the config after a
//    save, so such a key never looks saved. The dock
//    handles dirty tracking, the leave-with-unsaved guard, saving, network
//    failure, 409 ("Reload and keep my changes") and the confirm retry.
//    Read-only (no token): pass readonly={!ctx.editable} to each Field.
// 2. Add one entry below, where the section belongs in its group:
//      id        the URL hash (#settings/<id>); never rename one that shipped
//      group     one of GROUPS
//      title     the row's and the pane's heading
//      lede      one sentence under the heading
//      icon      a SettingsIcon name
//      keys      config key prefixes the section owns; an attention item whose
//                field starts with one links here
//      restarts  what reads these settings only when it starts (the save's
//                restart_needed), or [] when a save takes effect at once
//      summary   (config) => the row's second line, the current value in plain
//                words; only say what the data says
//      badge     optional (config) => { tone: 'warn'|'bad'|'info', text } | null
//      component the .svelte file
// Nothing else in the shell changes. A group with no sections is not shown,
// and a section that is not in this list has no row.
import WatchSection from './sections/Watch.svelte';
import AlertRulesSection from './sections/AlertRules.svelte';
import ThresholdsSection from './sections/Thresholds.svelte';
import { rulesSummary } from './rules.js';
import { watchSummary } from './watchSettings.js';
import NotificationsSection from './sections/Notifications.svelte';
import ServersSection from './sections/Servers.svelte';
import WakeSection from './sections/Wake.svelte';
import ProxmoxSection from './sections/Proxmox.svelte';
import ChatSection from './sections/Chat.svelte';
import { chatBadge, chatSummary } from './chat.js';
import BackupSection from './sections/Backup.svelte';
import CertificatesSection from './sections/Certificates.svelte';
import ImageUpdatesSection from './sections/ImageUpdates.svelte';
import { backupSummary, certificatesSummary, imageUpdatesSummary, insecureInUse } from './checks.js';

export const GROUPS = [
  { id: 'alerts', title: 'Alerts & messages' },
  { id: 'machines', title: 'Machines' },
  { id: 'checks', title: 'Backups & checks' },
];

const CHANNEL_NAMES = {
  telegram: 'Telegram',
  slack: 'Slack',
  discord: 'Discord',
  webhook: 'Webhook',
  ntfy: 'ntfy',
  gotify: 'Gotify',
};

// names lists a few names and counts the rest, so a long list does not make
// the row three lines tall.
export function names(list, none) {
  if (!list.length) return none;
  if (list.length <= 3) return list.join(', ');
  return `${list.slice(0, 2).join(', ')} and ${list.length - 2} more`;
}

const pct = (v) => (v === undefined || v === null || v === '' ? '?' : `${v}%`);

export const SECTIONS = [
  {
    id: 'watch',
    group: 'alerts',
    title: 'Watch',
    lede: 'Messages when something on the watch list restarts, and how much of that history to keep.',
    icon: 'eye',
    keys: ['watch'],
    restarts: ['watch'],
    summary: watchSummary,
    component: WatchSection,
  },
  {
    id: 'rules',
    group: 'alerts',
    title: 'Alert rules',
    lede: 'What watch checks on every round, and what it does when one trips.',
    icon: 'sliders',
    keys: ['alerts.rules', 'alert_rules'],
    restarts: ['watch', 'alerts'],
    summary: rulesSummary,
    badge: (c) => (c.alert_rules?.source === 'legacy' ? { tone: 'warn', text: 'In the old alerts.yaml' } : null),
    component: AlertRulesSection,
  },
  {
    id: 'thresholds',
    group: 'alerts',
    title: 'Thresholds',
    lede: 'How busy the CPU and how full the memory and disks get before homebutler says so, and which containers it leaves alone.',
    icon: 'gauge',
    keys: ['alerts.cpu', 'alerts.memory', 'alerts.disk', 'alerts.ignore', 'alerts.sustain'],
    restarts: ['watch', 'alerts'],
    summary: (c) => `Critical at ${pct(c.alerts?.cpu)} CPU, ${pct(c.alerts?.memory)} memory, ${pct(c.alerts?.disk)} disk`,
    component: ThresholdsSection,
  },
  {
    id: 'notifications',
    group: 'alerts',
    title: 'Notifications',
    lede: 'Where alerts and watch messages are sent.',
    icon: 'bell',
    keys: ['notify'],
    restarts: ['watch', 'alerts'],
    summary: (c) =>
      names(
        (c.notify ?? []).filter((ch) => ch.configured).map((ch) => CHANNEL_NAMES[ch.channel] ?? ch.channel),
        'None set up'
      ),
    component: NotificationsSection,
  },
  {
    id: 'chat',
    group: 'alerts',
    title: 'Chat',
    lede: 'Ask homebutler about this machine from Telegram.',
    icon: 'chat',
    keys: ['chat'],
    restarts: ['watch', 'chat'],
    summary: (c) => chatSummary(c.chat),
    badge: (c) => chatBadge(c.chat),
    component: ChatSection,
  },
  {
    id: 'servers',
    group: 'machines',
    title: 'Servers',
    lede: 'The machines homebutler reads over SSH, and this one.',
    icon: 'servers',
    keys: ['servers'],
    restarts: ['watch'],
    summary: (c) => names((c.servers ?? []).map((s) => s.name), 'None'),
    component: ServersSection,
  },
  {
    id: 'wake',
    group: 'machines',
    title: 'Wake targets',
    lede: 'Machines the dashboard and homebutler wake can turn on with a magic packet.',
    icon: 'power',
    keys: ['wake'],
    summary: (c) => names((c.wake ?? []).map((t) => t.name), 'None'),
    component: WakeSection,
  },
  {
    id: 'proxmox',
    group: 'machines',
    title: 'Proxmox',
    lede: 'The Proxmox VE hosts the dashboard reads, and with an action token starts, reboots and shuts down guests on.',
    icon: 'proxmox',
    keys: ['proxmox'],
    restarts: ['watch'],
    summary: (c) => names((c.proxmox ?? []).map((e) => e.name), 'Not set up'),
    // Only where nothing is checked: insecure beside a pin or a CA file is
    // overridden by them, and the section says so.
    badge: (c) => ((c.proxmox ?? []).some(insecureInUse) ? { tone: 'warn', text: 'Certificate not checked' } : null),
    component: ProxmoxSection,
  },
  {
    id: 'backup',
    group: 'checks',
    title: 'Backup',
    lede: 'Where archives go and how many to keep.',
    icon: 'archive',
    keys: ['backup'],
    restarts: [],
    summary: (c) => backupSummary(c.backup),
    component: BackupSection,
  },
  {
    id: 'certificates',
    group: 'checks',
    title: 'Certificates',
    lede: 'The hosts whose TLS certificate doctor reads, to warn before one expires.',
    icon: 'shield',
    keys: ['certificates'],
    restarts: [],
    summary: (c) => certificatesSummary(c),
    component: CertificatesSection,
  },
  {
    id: 'images',
    group: 'checks',
    title: 'Image update checks',
    lede: 'Whether doctor asks the registries if a running image has a newer version.',
    icon: 'refresh',
    keys: ['doctor.image_updates'],
    restarts: [],
    summary: (c) => imageUpdatesSummary(c.doctor),
    component: ImageUpdatesSection,
  },
];

export function sectionById(id) {
  return SECTIONS.find((s) => s.id === id) ?? null;
}

// sectionFor is the section that owns a config key, by the longest matching
// prefix, or null when no section on this screen does.
export function sectionFor(key, sections = SECTIONS) {
  let best = null;
  let length = -1;
  for (const s of sections) {
    for (const prefix of s.keys ?? []) {
      const hit = key === prefix || key.startsWith(`${prefix}.`) || key.startsWith(`${prefix}[`);
      if (hit && prefix.length > length) {
        best = s.id;
        length = prefix.length;
      }
    }
  }
  return best;
}
