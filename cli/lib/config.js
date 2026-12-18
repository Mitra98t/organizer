// Where the CLI remembers server, token and workspace: ~/.config/organizer/cli.json (readable only by you).
// The variables ORGANIZER_URL, ORGANIZER_TOKEN and ORGANIZER_WS take precedence (handy in scripts).
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';

const DIR = path.join(process.env.XDG_CONFIG_HOME || path.join(os.homedir(), '.config'), 'organizer');
export const CONFIG_FILE = path.join(DIR, 'cli.json');

export function loadConfig() {
  try {
    return JSON.parse(fs.readFileSync(CONFIG_FILE, 'utf8'));
  } catch {
    return {};
  }
}

// Written whole or not at all: a new file next to it, then renamed over it. Whoever reads it at that moment (org files
// run reads folders.json while org files connect writes it) finds the old one or the new one, never half of one.
export function writeAtomic(file, text) {
  const tmp = `${file}.${process.pid}.tmp`;
  fs.writeFileSync(tmp, text, { mode: 0o600 });
  fs.chmodSync(tmp, 0o600);
  fs.renameSync(tmp, file);
}

export function saveConfig(cfg) {
  fs.mkdirSync(DIR, { recursive: true, mode: 0o700 });
  writeAtomic(CONFIG_FILE, `${JSON.stringify(cfg, null, 2)}\n`);
}

export const removeConfig = () => fs.rmSync(CONFIG_FILE, { force: true });

export function settings() {
  const c = loadConfig();
  const env = process.env;
  return {
    server: env.ORGANIZER_URL || c.server,
    token: env.ORGANIZER_TOKEN || c.token,
    workspace: env.ORGANIZER_WS || c.workspace,
  };
}
