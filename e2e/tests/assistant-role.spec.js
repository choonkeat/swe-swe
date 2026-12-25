import { test, expect } from './_helpers/reaper.js';
import { execSync } from 'child_process';
import { openSessionViaPost } from './_helpers/sessions.js';

// Which session is the Assistant, against real sessions: the server's record
// decides, not the name a session has.

function container() {
  const name = execSync('docker ps --format "{{.Names}}" | grep e2e | grep swe-swe | grep -v traefik | head -1').toString().trim();
  if (!name) throw new Error('No e2e swe-swe container found');
  return name;
}

// The session's own MCP key, from the command line of an MCP server its agent runs.
async function mcpKey(uuid) {
  let key = '';
  await expect.poll(() => {
    key = execSync(`docker exec ${container()} sh -c 'cat /proc/[0-9]*/cmdline 2>/dev/null | tr "\\0" "\\n" | grep -oP "${uuid}/browser/start\\?key=\\K[a-f0-9]{64}" | head -1'`).toString().trim();
    return key;
  }, { message: `no MCP_AUTH_KEY for ${uuid}`, timeout: 30_000, intervals: [1000] }).toBeTruthy();
  return key;
}

async function callTool(page, key, name, args = {}) {
  const rpc = async (id, method, params) => {
    const resp = await page.request.post(`/mcp?key=${key}`, {
      headers: { Accept: 'application/json, text/event-stream' },
      data: { jsonrpc: '2.0', id, method, params },
    });
    const text = await resp.text();
    const line = text.split('\n').find((l) => l.startsWith('data: '));
    return JSON.parse(line ? line.slice(6) : text);
  };
  await rpc(0, 'initialize', { protocolVersion: '2025-03-26', capabilities: {}, clientInfo: { name: 'e2e', version: '1' } });
  const { result, error } = await rpc(1, 'tools/call', { name, arguments: args });
  if (error || result.isError) throw new Error(JSON.stringify(error || result));
  return JSON.parse(result.content[0].text);
}

const shown = async (page) => (await (await page.request.get('/api/homepage/assistant')).json()).uuid;

test('one session holds the Assistant role, whatever the names say', async ({ page }) => {
  test.setTimeout(120_000);
  // A session starts once its page connects, so stay on it until it runs.
  const first = await openSessionViaPost(page, { session: 'chat', name: 'Login page' });
  const firstKey = await mcpKey(first);
  const worker = await openSessionViaPost(page, { session: 'chat', name: 'Work' });
  const workerKey = await mcpKey(worker);

  await callTool(page, workerKey, 'set_session_name', { name: 'Assistant full width and focus' });
  expect(await shown(page)).toBeUndefined();

  const answers = await Promise.all([firstKey, workerKey].map((k) => callTool(page, k, 'claim_assistant_role')));
  expect(answers.filter((a) => a.claimed)).toHaveLength(1);
  const holder = answers[0].claimed ? first : worker;
  const [other, otherKey] = holder === first ? [worker, workerKey] : [first, firstKey];
  expect(answers.map((a) => a.assistant.uuid)).toEqual([holder, holder]);
  expect(await shown(page)).toBe(holder);
  const rows = await callTool(page, otherKey, 'list_sessions');
  expect(rows.filter((r) => r.holdsAssistantRole).map((r) => r.uuid)).toEqual([holder]);

  // The refused one's link opens the Assistant.
  await page.goto(answers.find((a) => !a.claimed).assistant.url);
  await expect(page).toHaveURL(new RegExp(holder));

  // The other one stays a card on the homepage; the role is free as soon as the holder ends.
  await page.goto('/');
  await expect(page.locator('.sessions-list').first()).toContainText(other === worker ? 'Assistant full width' : 'Login page');
  expect((await page.request.post(`/api/session/${holder}/end`)).status()).toBe(202);
  expect(await shown(page)).toBeUndefined();
  expect((await callTool(page, otherKey, 'claim_assistant_role')).claimed).toBe(true);
  expect(await shown(page)).toBe(other);
});
