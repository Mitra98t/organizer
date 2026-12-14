// org mcp: Organizer as an MCP server (Model Context Protocol, JSON-RPC on standard input and output, one message per
// line). The bots' agent hands it to the AI agent when a conversation starts (cmd-agent.js): the agent reaches
// Organizer through its tool, with the bot's account and permissions, like a person with the CLI. Any MCP client can
// use it too (Claude Desktop, Claude Code: "command": "org", "args": ["mcp"]), with the account org is signed in with.
//
// One tool, org: an Organizer CLI command with its arguments as a list. It runs as a program of its own (this same
// CLI, never through a shell): no quoting to get wrong, no pipes, and in agent mode (ORG_AGENT_DIR) it keeps to the
// bot's folders as when the bot runs it. Its description holds the list of the commands (org help).
import { spawn, spawnSync } from 'node:child_process';
import { fileURLToPath } from 'node:url';
import { VERSION } from './client.js';
import { tr } from './i18n.js';

const ORG_JS = fileURLToPath(new URL('../bin/org.js', import.meta.url));
const CALL_TIMEOUT = 3 * 60e3;
const OUT_MAX = 200000; // characters of a command's output given back (a long listing is cut, and says so)
const NOT_HERE = ['mcp', 'agent', 'login', 'logout']; // not from a tool: the sign-in and the agent stay as they are
// eslint-disable-next-line no-control-regex
const ANSI = /\x1b\[[0-9;]*m/g;

const env = () => ({ ...process.env, NO_COLOR: '1', FORCE_COLOR: '0' });

// The commands' list, for the tool's description: read once from org help.
let helpText = null;
function orgHelp() {
  if (helpText === null) {
    const r = spawnSync(process.execPath, ['--disable-warning=ExperimentalWarning', ORG_JS, 'help'], { env: env(), encoding: 'utf8', timeout: 20000 });
    helpText = String(r.stdout || '').replace(ANSI, '').trim();
  }
  return helpText;
}

export function tools() {
  return [{
    name: 'org',
    description: `Runs one Organizer CLI command and returns what it prints. args is the command line as a list, without "org": \
["ls"], ["show", "12"], ["item", "set", "SCH-042", "-n", "Relay board"], ["chat", "send", "-c", "lab", "Done: SCH-060 in Boards."]. \
A text with spaces is one element of the list, as it is (no quotes, no escaping). ["COMMAND", "--help"] gives a command's options; \
add "--json" for data to work on. input is given on standard input, for the options that read a file named "-" (--body-file -).

${orgHelp()}`,
    inputSchema: {
      type: 'object',
      properties: {
        args: { type: 'array', items: { type: 'string' }, description: 'The command and its arguments, e.g. ["item", "show", "SCH-042"]' },
        input: { type: 'string', description: 'Optional text for standard input' },
      },
      required: ['args'],
      additionalProperties: false,
    },
    annotations: { title: 'Organizer', openWorldHint: false },
  }];
}

// Runs the command; the answer is its output (and its errors), isError when it fails.
export function runOrg({ args, input } = {}) {
  if (!Array.isArray(args) || !args.length || !args.every(a => typeof a === 'string')) {
    return Promise.resolve({ text: tr('args must be a non-empty list of strings, e.g. ["ls"]'), error: true });
  }
  if (NOT_HERE.includes(args[0])) return Promise.resolve({ text: tr('org {cmd} is not available from the tool', { cmd: args[0] }), error: true });
  return new Promise(resolve => {
    const p = spawn(process.execPath, ['--disable-warning=ExperimentalWarning', ORG_JS, ...args], { env: env(), stdio: ['pipe', 'pipe', 'pipe'] });
    let out = '';
    const add = d => { if (out.length < OUT_MAX * 2) out += d; };
    p.stdout.on('data', add);
    p.stderr.on('data', add);
    const timer = setTimeout(() => p.kill('SIGTERM'), CALL_TIMEOUT);
    p.on('error', e => { clearTimeout(timer); resolve({ text: e.message, error: true }); });
    p.on('close', code => {
      clearTimeout(timer);
      let text = out.replace(ANSI, '').trimEnd();
      if (text.length > OUT_MAX) text = `${text.slice(0, OUT_MAX)}\n… ${tr('(cut: {n} more characters; narrow the command, or use --json and fewer results)', { n: text.length - OUT_MAX })}`;
      if (code === null) text = `${text}\n${tr('(stopped: it took more than {min} minutes)', { min: CALL_TIMEOUT / 60e3 })}`.trim();
      resolve({ text: text || (code === 0 ? tr('(done, no output)') : tr('(failed, no output)')), error: code !== 0 });
    });
    p.stdin.end(typeof input === 'string' ? input : '');
  });
}

// One JSON-RPC message → the answer (null for notifications).
export async function handle(msg) {
  const { id, method, params } = msg;
  const ok = result => (id === undefined ? null : { jsonrpc: '2.0', id, result });
  const err = (code, message) => (id === undefined ? null : { jsonrpc: '2.0', id, error: { code, message } });
  switch (method) {
    case 'initialize':
      return ok({
        protocolVersion: typeof params?.protocolVersion === 'string' ? params.protocolVersion : '2025-06-18',
        capabilities: { tools: { listChanged: false } },
        serverInfo: { name: 'organizer', title: 'Organizer', version: VERSION },
        instructions: 'Organizer (todos, journal, mail, projects, inventory, documents, chat of a small team) through its CLI: the org tool.',
      });
    case 'ping':
      return ok({});
    case 'tools/list':
      return ok({ tools: tools() });
    case 'tools/call': {
      if (params?.name !== 'org') return err(-32602, `Unknown tool: ${params?.name}`);
      const r = await runOrg(params.arguments || {});
      return ok({ content: [{ type: 'text', text: r.text }], isError: r.error });
    }
    default:
      if (method?.startsWith('notifications/')) return null;
      return err(-32601, `Method not found: ${method}`);
  }
}

export default {
  mcp: {
    usage: 'mcp',
    summary: tr('Organizer as an MCP server on standard input and output, for AI agents (the bots\' agent uses it; also Claude Desktop or Claude Code: command org, args ["mcp"])'),
    async run() {
      process.stdin.setEncoding('utf8');
      let buf = '';
      const send = m => m && process.stdout.write(`${JSON.stringify(m)}\n`);
      process.stdin.on('data', chunk => {
        buf += chunk;
        let nl;
        while ((nl = buf.indexOf('\n')) >= 0) {
          const line = buf.slice(0, nl).trim();
          buf = buf.slice(nl + 1);
          if (!line) continue;
          let msg;
          try {
            msg = JSON.parse(line);
          } catch {
            send({ jsonrpc: '2.0', id: null, error: { code: -32700, message: 'Parse error' } });
            continue;
          }
          // Calls answer as they finish: a slow command does not hold the others.
          handle(msg).then(send, e => send({ jsonrpc: '2.0', id: msg.id ?? null, error: { code: -32603, message: e.message } }));
        }
      });
      await new Promise(resolve => process.stdin.on('end', resolve));
    },
  },
};
