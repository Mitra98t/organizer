// The window to choose a folder, on the screen of this computer (the app's "Connect a folder" button): macOS's own, so
// what is connected is always chosen by who is in front of the computer, never by the server or the browser.
import { spawn } from 'node:child_process';

// What it says arrives as an argument, never inside the script.
const PANEL = `
ObjC.import('AppKit');
function run(argv) {
  const app = $.NSApplication.sharedApplication;
  app.setActivationPolicy($.NSApplicationActivationPolicyAccessory);
  const p = $.NSOpenPanel.openPanel;
  p.canChooseFiles = false;
  p.canChooseDirectories = true;
  p.allowsMultipleSelection = false;
  p.message = $(argv[0]);
  p.prompt = $(argv[1]);
  p.level = $.NSFloatingWindowLevel;
  app.activateIgnoringOtherApps(true);
  return p.runModal == $.NSModalResponseOK ? ObjC.unwrap(p.URL.path) : '';
}`;

// Another program that prints a path can take its place (ORG_FOLDER_PICKER: the tests, other systems).
const other = process.env.ORG_FOLDER_PICKER;
export const canPick = !!other || process.platform === 'darwin';

// The folder chosen, or '' (cancelled, or signal closed the window).
export function pickFolder(message, button, { signal }) {
  const [cmd, args] = other ? [other, [message, button]] : ['/usr/bin/osascript', ['-l', 'JavaScript', '-e', PANEL, message, button]];
  return new Promise((resolve, reject) => {
    const p = spawn(cmd, args, { stdio: ['ignore', 'pipe', 'pipe'], signal });
    let out = '';
    let err = '';
    p.stdout.setEncoding('utf8').on('data', d => { out += d; });
    p.stderr.setEncoding('utf8').on('data', d => { err += d; });
    p.once('error', e => (signal.aborted ? resolve('') : reject(e)));
    p.once('close', code => (signal.aborted ? resolve('') : code ? reject(new Error(err.trim() || `exit ${code}`)) : resolve(out.replace(/\n$/, ''))));
  });
}
