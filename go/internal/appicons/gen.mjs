// The app icons' descriptions (public/js/appicons.js, with the colours of public/js/themes.js) as icons.json for the
// Go server: `go generate ./internal/appicons` (needs Node). The JSON is committed, so building needs no Node; a test
// fails when it is behind public/js.
import fs from 'node:fs';
import { APP_ICONS } from '../../../public/js/appicons.js';

const icons = APP_ICONS.map(({ id, glyph, bg, bg2 = null, box = null, mark }) => ({ id, glyph, bg, bg2, box, mark }));
const out = `${JSON.stringify(icons, null, 1)}\n`;
if (process.argv[2] === '--stdout') process.stdout.write(out);
else fs.writeFileSync(new URL('./icons.json', import.meta.url), out);
