// The changes of an item's history (server/history.js diffStates) in words, for org item history and org proj activity.
import { c } from './term.js';
import { tr } from './i18n.js';

const FIELD = {
  code: () => tr('code'), name: () => tr('description'), category: () => tr('category'), firmware: () => 'firmware', location: () => tr('location'),
  qty: () => tr('quantity'), url: () => 'link', status: () => tr('status'), notes: () => tr('notes'),
};
const STATUS = { '': () => tr('active'), evaluation: () => tr('being evaluated'), outdated: () => tr('outdated'), discarded: () => tr('discarded') };
const val = (f, v) => (f === 'status' ? (STATUS[v] || (() => v))() : v === '' || v == null ? '—' : String(v));
const DOC_FIELD = { label: () => tr('name'), kind: () => tr('kind'), version: () => tr('version') };

export function changeText(ch) {
  switch (ch.k) {
    case 'start': return tr('history starts');
    case 'deleted': return tr('moved to the trash');
    case 'restored': return tr('restored from the trash');
    case 'field': return ch.f === 'notes' ? tr('notes changed') : `${FIELD[ch.f]?.() ?? ch.f}: ${c.dim(val(ch.f, ch.from))} → ${val(ch.f, ch.to)}`;
    case 'alias+': return `${c.green('+')} ${tr('alternative code')} ${c.cyan(ch.code)}`;
    case 'alias-': return `${c.red('−')} ${tr('alternative code')} ${c.cyan(ch.code)}`;
    case 'child+': return `${c.green('+')} ${tr('component')} ${c.cyan(ch.code)}`;
    case 'child-': return `${c.red('−')} ${tr('component')} ${c.cyan(ch.code)}`;
    case 'doc+': return `${c.green('+')} ${tr('document')} ${ch.name}`;
    case 'doc-': return `${c.red('−')} ${tr('document')} ${ch.name}`;
    case 'docfile': return `${tr('new file for {name}', { name: ch.name })}${ch.version ? ` (${ch.from && ch.from !== ch.version ? `${ch.from} → ` : ''}${ch.version})` : ''}`;
    case 'docmeta': return `${ch.name}: ${DOC_FIELD[ch.f]?.() ?? ch.f} ${c.dim(val(ch.f, ch.from))} → ${val(ch.f, ch.to)}`;
    default: return ch.k;
  }
}
