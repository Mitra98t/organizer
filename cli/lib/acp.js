// A client of the Agent Client Protocol (https://agentclientprotocol.com): JSON-RPC 2.0 on the standard input and output
// of an agent program (claude-agent-acp for Claude Code, codex-acp, opencode acp…), one message per line. The bots'
// agent (cmd-agent.js) starts one per bot and opens a session for each answer; the agent reaches Organizer through
// the MCP server given to the session (org mcp).
import { spawn } from 'node:child_process';

export const PROTOCOL_VERSION = 1;

export class AcpAgent {
  // command: [program, ...args]; onUpdate(sessionId, update) for session/update; onRequest(method, params) for the
  // agent's requests (permissions…), returning the result or throwing { code, message }.
  constructor(command, { env, cwd, onUpdate = () => {}, onRequest = null, onExit = () => {}, onStderr = () => {} } = {}) {
    this.pending = new Map();
    this.nextId = 1;
    this.onUpdate = onUpdate;
    this.onRequest = onRequest;
    this.closed = false;
    this.proc = spawn(command[0], command.slice(1), { env, cwd, stdio: ['pipe', 'pipe', 'pipe'] });
    let buf = '';
    this.proc.stdout.setEncoding('utf8');
    this.proc.stdout.on('data', chunk => {
      buf += chunk;
      let nl;
      while ((nl = buf.indexOf('\n')) >= 0) {
        const line = buf.slice(0, nl).trim();
        buf = buf.slice(nl + 1);
        if (line) this.receive(line);
      }
    });
    this.proc.stderr.setEncoding('utf8');
    this.proc.stderr.on('data', onStderr);
    const end = why => {
      if (this.closed) return;
      this.closed = true;
      for (const { reject } of this.pending.values()) reject(Object.assign(new Error(why), { code: 'EXITED' }));
      this.pending.clear();
      onExit(why);
    };
    this.proc.on('error', e => end(e.message));
    this.proc.on('exit', (code, signal) => end(signal ? `stopped (${signal})` : `ended (${code})`));
    this.proc.stdin.on('error', () => {}); // a write after it ended: the exit says why
  }

  send(msg) {
    if (!this.closed) this.proc.stdin.write(`${JSON.stringify({ jsonrpc: '2.0', ...msg })}\n`);
  }

  request(method, params) {
    if (this.closed) return Promise.reject(Object.assign(new Error('the agent is not running'), { code: 'EXITED' }));
    const id = this.nextId++;
    return new Promise((resolve, reject) => {
      this.pending.set(id, { resolve, reject });
      this.send({ id, method, params });
    });
  }

  notify(method, params) {
    this.send({ method, params });
  }

  async receive(line) {
    let msg;
    try {
      msg = JSON.parse(line);
    } catch {
      return; // not a message (a stray log line)
    }
    if (msg.id !== undefined && !msg.method) { // an answer to one of ours
      const p = this.pending.get(msg.id);
      if (!p) return;
      this.pending.delete(msg.id);
      if (msg.error) p.reject(Object.assign(new Error(msg.error.message || 'error'), { code: msg.error.code, data: msg.error.data }));
      else p.resolve(msg.result);
      return;
    }
    if (msg.method === 'session/update') {
      this.onUpdate(msg.params?.sessionId, msg.params?.update || {});
      return;
    }
    if (msg.id === undefined) return; // another notification
    try {
      if (!this.onRequest) throw { code: -32601, message: `Method not found: ${msg.method}` };
      this.send({ id: msg.id, result: await this.onRequest(msg.method, msg.params || {}) });
    } catch (e) {
      this.send({ id: msg.id, error: { code: typeof e?.code === 'number' ? e.code : -32603, message: e?.message || String(e) } });
    }
  }

  stop() {
    if (this.closed) return;
    this.proc.kill('SIGTERM');
    setTimeout(() => { if (!this.closed) this.proc.kill('SIGKILL'); }, 3000).unref?.();
  }
}

// The permission asked by the agent, answered: the first option of the given kind (allow_once, reject_once…).
export const pickOption = (options, ...kinds) => {
  for (const k of kinds) {
    const o = (options || []).find(x => x.kind === k);
    if (o) return { outcome: { outcome: 'selected', optionId: o.optionId } };
  }
  return { outcome: { outcome: 'cancelled' } };
};

// An MCP server of Claude Code's shape ({command, args, env} or {type: 'http', url, headers}) as ACP wants it.
export function acpServer(name, s) {
  const pairs = o => Object.entries(o || {}).map(([k, v]) => ({ name: k, value: String(v) }));
  if (s.type === 'http' || s.type === 'sse') return { type: s.type, name, url: s.url, headers: pairs(s.headers) };
  return { name, command: s.command, args: s.args || [], env: pairs(s.env) };
}
