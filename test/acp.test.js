// The bots' agent with ACP: the client of the Agent Client Protocol against a small fake agent, the shell commands a bot
// may run, and Organizer's MCP server (org mcp).
// Unit tests of the CLI's modules (cli/lib): not part of the server's HTTP contract (see test/README.md).
import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';

const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'organizer-acp-test-'));
process.env.XDG_CONFIG_HOME = dir; // the agent's module reads its folder from here: nothing of the real one
const { AcpAgent, pickOption, acpServer } = await import('../cli/lib/acp.js');
const { commandAllowed, orgAction, decide, programReads } = await import('../cli/lib/cmd-agent.js');
const { handle } = await import('../cli/lib/cmd-mcp.js');
const { VERSION } = await import('../cli/lib/client.js');

// An agent that answers a prompt with some text, a tool call whose input comes later, and a permission question;
// what the client chose comes back in its last words.
const FAKE = `
let buf = '';
let next = 100;
const waiting = new Map();
const send = m => process.stdout.write(JSON.stringify({ jsonrpc: '2.0', ...m }) + '\\n');
const update = u => send({ method: 'session/update', params: { sessionId: 's1', update: u } });
process.stdin.on('data', d => {
  buf += d;
  let nl;
  while ((nl = buf.indexOf('\\n')) >= 0) {
    const m = JSON.parse(buf.slice(0, nl));
    buf = buf.slice(nl + 1);
    if (m.id !== undefined && !m.method) { waiting.get(m.id)?.(m.result); continue; }
    if (m.method === 'initialize') send({ id: m.id, result: { protocolVersion: 1, agentCapabilities: {} } });
    else if (m.method === 'session/new') send({ id: m.id, result: { sessionId: 's1', cwd: m.params.cwd, servers: m.params.mcpServers.length } });
    else if (m.method === 'session/prompt') {
      update({ sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: 'Looking. ' } });
      update({ sessionUpdate: 'tool_call', toolCallId: 't1', title: 'Terminal', rawInput: {} });
      update({ sessionUpdate: 'tool_call_update', toolCallId: 't1', rawInput: { command: 'uname -a' } });
      const id = next++;
      waiting.set(id, r => {
        update({ sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: 'chose ' + r.outcome.optionId } });
        send({ id: m.id, result: { stopReason: 'end_turn' } });
      });
      send({ id, method: 'session/request_permission', params: { sessionId: 's1', toolCall: { toolCallId: 't1', title: 'Terminal', rawInput: { command: 'uname -a' } },
        options: [{ optionId: 'yes', kind: 'allow_once', name: 'Allow' }, { optionId: 'no', kind: 'reject_once', name: 'Reject' }] } });
    } else if (m.method === 'fs/nothing') send({ id: m.id, result: {} });
    else if (m.id !== undefined) send({ id: m.id, error: { code: -32601, message: 'Method not found' } });
  }
});
`;

test('ACP client: initialize, session, the updates of a prompt, a permission refused', async () => {
  const script = path.join(dir, 'fake-agent.mjs');
  fs.writeFileSync(script, FAKE);
  const updates = [];
  const asked = [];
  const agent = new AcpAgent([process.execPath, script], {
    onUpdate: (sid, u) => updates.push([sid, u.sessionUpdate, u.content?.text || u.rawInput?.command || '']),
    onRequest: async (method, params) => {
      asked.push([method, params.toolCall.rawInput.command]);
      return pickOption(params.options, 'reject_once');
    },
  });
  assert.equal((await agent.request('initialize', { protocolVersion: 1 })).protocolVersion, 1);
  const s = await agent.request('session/new', { cwd: dir, mcpServers: [acpServer('organizer', { command: 'org', args: ['mcp'], env: { A: 1 } })] });
  assert.deepEqual([s.sessionId, s.servers], ['s1', 1]);
  assert.deepEqual((await agent.request('session/prompt', { sessionId: 's1', prompt: [{ type: 'text', text: 'hi' }] })).stopReason, 'end_turn');
  assert.deepEqual(asked, [['session/request_permission', 'uname -a']]);
  assert.deepEqual(updates.map(u => u.slice(1)), [
    ['agent_message_chunk', 'Looking. '], ['tool_call', ''], ['tool_call_update', 'uname -a'], ['agent_message_chunk', 'chose no'],
  ]);
  await assert.rejects(agent.request('session/unknown', {}), /Method not found/);
  agent.stop();
  await new Promise(r => setTimeout(r, 200));
  assert.equal(agent.closed, true);
  await assert.rejects(agent.request('initialize', {}), /not running/);
  // An MCP server of Claude Code's shape, as ACP wants it.
  assert.deepEqual(acpServer('cad', { command: 'cad', args: ['--mcp'], env: { PORT: 7 } }), { name: 'cad', command: 'cad', args: ['--mcp'], env: [{ name: 'PORT', value: '7' }] });
  assert.deepEqual(acpServer('web', { type: 'http', url: 'https://mcp.example/x', headers: { K: 'v' } }), { type: 'http', name: 'web', url: 'https://mcp.example/x', headers: [{ name: 'K', value: 'v' }] });
  assert.deepEqual(pickOption([{ optionId: 'a', kind: 'allow_always' }], 'reject_once'), { outcome: { outcome: 'cancelled' } });
});

test('shell commands of a bot: only a program of its list, alone, not to install or download', () => {
  const P = ['python3', 'kicad-cli'];
  for (const ok of ['python3 calc.py', 'python3 -c "print(6*7)"', 'kicad-cli sch export pdf board.kicad_sch',
    'python3 -c "import random; print(random.randint(1, 9))"', "python3 -c 'import os; print(1)'", "python3 -c '$(whoami)'"]) {
    assert.equal(commandAllowed(ok, P), true, ok); // what is quoted is text
  }
  for (const no of ['python3 -c "$(whoami)"', 'python3 -c "print(1)" | tee x', 'python3 "open', 'cat memory.md 2>/dev/null']) assert.equal(commandAllowed(no, P), false, no);
  for (const no of ['uname -a', 'ls', 'python3 -m pip install numpy', 'pip install x', 'curl https://x.example', 'python3 a.py; rm -rf ~',
    'python3 a.py | tee out', 'python3 $(whoami)', 'python3 a.py > /etc/x', 'python3 `id`', 'python3 a.py\nrm x', '']) {
    assert.equal(commandAllowed(no, P), false, no);
  }
  assert.equal(commandAllowed('curl https://x.example', ['curl']), true, 'a program given on purpose');
});

test('org mcp: the org tool with the CLI\'s commands; sign-in and the agent not from it', async () => {
  const init = await handle({ jsonrpc: '2.0', id: 1, method: 'initialize', params: { protocolVersion: '2025-06-18' } });
  assert.deepEqual([init.result.protocolVersion, init.result.serverInfo.name], ['2025-06-18', 'organizer']);
  assert.equal(await handle({ jsonrpc: '2.0', method: 'notifications/initialized' }), null);
  const [tool] = (await handle({ jsonrpc: '2.0', id: 2, method: 'tools/list' })).result.tools;
  assert.equal(tool.name, 'org');
  assert.match(tool.description, /org mail topic/, 'the list of the commands is in the description');
  const call = async args => (await handle({ jsonrpc: '2.0', id: 3, method: 'tools/call', params: { name: 'org', arguments: { args } } })).result;
  assert.deepEqual(await call(['--version']), { content: [{ type: 'text', text: VERSION }], isError: false });
  for (const no of [['login', 'https://x.example'], ['agent', 'run'], ['mcp']]) assert.equal((await call(no)).isError, true, no[0]);
  assert.equal((await call([])).isError, true);
  assert.equal((await handle({ jsonrpc: '2.0', id: 4, method: 'tools/call', params: { name: 'other' } })).error.code, -32602);
  assert.equal((await handle({ jsonrpc: '2.0', id: 5, method: 'resources/list' })).error.code, -32601);
});

test('approvals: what the agent lets through by itself, what it asks the people, what it refuses', () => {
  assert.deepEqual(orgAction(['item', 'SCH']), { key: 'org item ls', kind: 'read' });
  assert.deepEqual(orgAction(['doc', 'get', '3']), { key: 'org doc get', kind: 'read' });
  assert.deepEqual(orgAction(['item', 'history', 'SCH-042']), { key: 'org item history', kind: 'read' });
  assert.deepEqual(orgAction(['item', 'history', 'SCH-042', '--note', 'bench ok']), { key: 'org item history --note', kind: 'change' });
  assert.deepEqual(orgAction(['chat', 'send', '-c', 'lab', 'done']), { key: 'org chat send', kind: 'answer' });
  assert.deepEqual(orgAction(['item', 'set', 'SCH-042', '-n', 'Relay']), { key: 'org item set', kind: 'change' });
  assert.deepEqual(orgAction(['item', 'rm', 'SCH-042']), { key: 'org item rm', kind: 'delete' });
  assert.deepEqual(orgAction(['api', 'POST', '/entries']), { key: 'org api', kind: 'change' });
  assert.deepEqual(orgAction(['api', 'PATCH', '/entries/27', '{"after":[60,118]}']), { key: 'org api', kind: 'change' }, 'dependencies: a change');
  assert.deepEqual(orgAction(['api', 'DELETE', '/entries/27']), { key: 'org api', kind: 'delete' });
  assert.deepEqual(orgAction(['api', 'GET', '/me']), { key: 'org api', kind: 'read' });
  const org = (...args) => ({ title: 'mcp__organizer__org', rawInput: { args } });
  const sh = command => ({ title: 'Terminal', rawInput: { command } });
  const conf = (approvals, always = []) => ({ programs: ['python3'], approvals, always });
  // edits (the default): changes run, deletions ask; programs out of the list ask, blocked uses are refused.
  assert.equal(decide(org('item', 'set', 'X', '-n', 'y'), conf('edits')), 'allow');
  assert.deepEqual(decide(org('item', 'rm', 'X'), conf('edits')), { ask: 'org item rm X', key: 'org item rm' });
  assert.equal(decide(org('item', 'rm', 'X'), conf('edits', ['org item rm'])), 'allow', 'allowed for good');
  assert.equal(decide(sh('python3 calc.py'), conf('edits')), 'allow');
  assert.deepEqual(decide(sh('uname -a'), conf('edits')), { ask: 'uname -a', key: 'run uname' });
  assert.equal(decide(sh('uname -a'), conf('edits', ['run uname'])), 'allow');
  assert.equal(decide(sh('pip install numpy'), conf('all')), 'deny', 'never, at any level');
  // ask: every change asks, reads and answers never.
  assert.deepEqual(decide(org('item', 'set', 'X'), conf('ask')), { ask: 'org item set X', key: 'org item set' });
  assert.equal(decide(org('chat', 'send', '-c', 'lab', 'ok'), conf('ask')), 'allow');
  assert.equal(decide(org('show', '12'), conf('ask')), 'allow');
  // all: nothing asks (programs still in the sandbox).
  assert.equal(decide(org('rm', '12'), conf('all')), 'allow');
  assert.equal(decide(sh('uname -a'), conf('all')), 'allow');
  assert.deepEqual(decide({ title: 'Write' }, conf('edits')), { ask: 'Write', key: 'tool Write' });
});

test('programs read where they are installed and their own settings in the home', () => {
  const home = fs.mkdtempSync(path.join(os.tmpdir(), 'org-home-'));
  fs.mkdirSync(path.join(home, 'Library/Preferences/kicad'), { recursive: true });
  fs.mkdirSync(path.join(home, 'tools/bin'), { recursive: true });
  const tool = path.join(home, 'tools/bin/fakecad');
  fs.writeFileSync(tool, '#!/bin/sh\n', { mode: 0o755 });
  const PATH = process.env.PATH;
  process.env.PATH = `${path.dirname(tool)}:${PATH}`;
  try {
    const reads = programReads(['kicad-cli', 'fakecad', 'python3'], fs.realpathSync(home));
    assert.ok(reads.includes(path.join(fs.realpathSync(home), 'Library/Preferences/kicad')), 'KiCad library tables');
    assert.ok(reads.includes(path.join(fs.realpathSync(home), 'tools')), 'a program installed in the home');
    assert.ok(reads.includes(path.dirname(tool)), 'the folder of the command');
    assert.ok(!reads.some(d => d.endsWith('.config/kicad')), 'only folders that exist');
    assert.ok(!reads.includes(fs.realpathSync(home)) && !reads.includes('/'), 'never the whole home nor the root');
  } finally {
    process.env.PATH = PATH;
    fs.rmSync(home, { recursive: true, force: true });
  }
});
