// Notifications from the terminal: where you were mentioned, what was assigned or shared with you, the channels'
// messages. Handy for a bot too (it reads what it was asked and marks it read).
import { c } from './term.js';
import { tr, LANG } from './i18n.js';

const LOCALE = LANG === 'it' ? 'it-IT' : 'en-GB';

export default {
  notifications: {
    usage: tr('notifications [--all] [--read]'),
    summary: tr('your unread notifications (--all also the read ones); --read marks the ones shown as read'),
    options: { all: { type: 'boolean', short: 'a' }, read: { type: 'boolean' } },
    async run(ctx, pos, o) {
      const api = ctx.api();
      const list = await api.get(`/notifications${o.all ? '' : '?unread=1'}`);
      if (o.read && list.some(n => !n.read_at)) await api.post('/notifications/read', { ids: list.filter(n => !n.read_at).map(n => n.id) });
      if (ctx.json) return ctx.out(list);
      if (!list.length) return console.log(c.dim(o.all ? tr('No notifications') : tr('No unread notifications')));
      for (const n of [...list].reverse()) {
        const when = new Date(n.created_at).toLocaleString(LOCALE, { day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit' });
        const link = n.url ? c.dim(` ${n.url}`) : '';
        console.log(`${c.dim(when)} ${n.read_at ? n.title : c.bold(n.title)}${link}`);
        if (n.body) console.log(`  ${n.body.replace(/\n+/g, ' ')}`);
      }
    },
  },
};
