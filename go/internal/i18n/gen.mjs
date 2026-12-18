// Brings the Node server's catalog (server/locales/it.js) into it.json: `go generate ./internal/i18n` (needs Node).
// Texts only the Go server has (added to it.json by hand) stay; Node's translations win for the texts both have.
// The JSON is committed, so building needs no Node.
import fs from 'node:fs';
import it from '../../../server/locales/it.js';

const file = new URL('./it.json', import.meta.url);
let mine = {};
try {
  mine = JSON.parse(fs.readFileSync(file, 'utf8'));
} catch {}
fs.writeFileSync(file, JSON.stringify({ ...it, ...Object.fromEntries(Object.entries(mine).filter(([k]) => !(k in it))) }, null, 1) + '\n');
