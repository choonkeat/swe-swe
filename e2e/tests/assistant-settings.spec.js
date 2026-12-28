import { test, expect } from './_helpers/reaper.js';
import { execSync } from 'child_process';
import { endSessions, openSessionViaPost } from './_helpers/sessions.js';

// The Assistant prepares a settings change; nothing changes until the user
// applies it, and then in the browser that opened the link.

function container() {
  const name = execSync('docker ps --format "{{.Names}}" | grep e2e | grep swe-swe | grep -v -e traefik -e portal | head -1').toString().trim();
  if (!name) throw new Error('No e2e swe-swe container found');
  return name;
}

async function mcpKey(uuid) {
  let key = '';
  await expect.poll(() => {
    key = execSync(`docker exec ${container()} sh -c 'cat /proc/[0-9]*/cmdline 2>/dev/null | tr "\\0" "\\n" | grep -oP "${uuid}/browser/start\\?key=\\K[a-f0-9]{64}" | head -1'`).toString().trim();
    return key;
  }, { message: `no MCP_AUTH_KEY for ${uuid}`, timeout: 30_000, intervals: [1000] }).toBeTruthy();
  return key;
}

async function callTool(page, key, name, args = {}) {
  const resp = await page.request.post(`/mcp?key=${key}`, {
    headers: { Accept: 'application/json, text/event-stream' },
    data: { jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name, arguments: args } },
  });
  const text = await resp.text();
  const line = text.split('\n').find((l) => l.startsWith('data: '));
  const { result, error } = JSON.parse(line ? line.slice(6) : text);
  if (error || result.isError) throw new Error(JSON.stringify(error || result));
  return JSON.parse(result.content[0].text);
}

const dialog = (page) => page.locator('#change-dialog-overlay');
const theme = (page) => page.evaluate(() => document.documentElement.getAttribute('data-theme'));
const accent = (page) => page.evaluate(() => document.documentElement.getAttribute('style') || '');

test('a prepared change is applied once, by the user, in this browser', async ({ page }) => {
  test.setTimeout(120_000);
  const uuid = await openSessionViaPost(page, { session: 'chat', name: 'Helper' });
  const key = await mcpKey(uuid);
  const changes = [
    { setting: 'theme', value: 'light' }, { setting: 'server_color', value: '#dc2626' },
    { setting: 'username', value: 'Ann' }, { setting: 'chatlog_screenshots', value: 'small' },
  ];
  await expect(callTool(page, key, 'propose_settings_change', { changes })).rejects.toThrow(/only the Assistant/);
  expect((await callTool(page, key, 'claim_assistant_role')).claimed).toBe(true);
  const { url } = await callTool(page, key, 'propose_settings_change', { changes });

  // Another tab, open all along, follows theme and color without a reload.
  await page.goto('/');
  await page.evaluate(() => { localStorage.setItem('swe-swe-theme-mode', 'dark'); });
  await page.reload();
  expect(await theme(page)).toBe('dark');
  const before = await accent(page);
  const tab = await page.context().newPage();

  // Looking and cancelling changes nothing.
  await tab.goto(url);
  await expect(dialog(tab)).toContainText('Theme');
  await expect(dialog(tab).locator('.change-dialog__values').first()).toHaveText('DarktoLight');
  expect(new URL(tab.url()).hash).toBe('');
  if (process.env.SHOT) await tab.screenshot({ path: process.env.SHOT });
  await dialog(tab).getByRole('button', { name: 'Cancel' }).click();
  await expect(dialog(tab)).toBeHidden();
  expect(await theme(page)).toBe('dark');

  await tab.goto('about:blank');
  await tab.goto(url);
  await dialog(tab).getByRole('button', { name: 'Apply' }).click();
  await expect(tab.locator('#change-status')).toHaveText('Done.');
  await expect.poll(() => theme(page)).toBe('light');
  await expect.poll(() => accent(page)).not.toBe(before);
  await tab.reload();
  expect(await theme(tab)).toBe('light');
  await tab.locator('#settings-btn').click();
  await expect(tab.locator('#settings-username')).toHaveValue('Ann');
  await expect(tab.locator('#color-hex')).toHaveValue('#dc2626');
  await expect(tab.locator('input[name="chatlog-assets"][value="small"]')).toBeChecked();

  // The same link again only says so.
  await tab.goto('about:blank');
  await tab.goto(url);
  await expect(tab.locator('#change-status')).toHaveText('This change was applied already.');
  await expect(tab.locator('#change-apply')).toBeHidden();
  expect((await callTool(page, key, 'list_settings')).proposals.map((p) => p.state)).toEqual(['applied']);
  await endSessions(page, [uuid]);
});

test('an unknown link explains itself, on a phone too', async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 667 });
  await page.goto('/#change/' + '0'.repeat(32));
  await expect(page.locator('#change-status')).toHaveText('This change has expired. Ask the Assistant again.');
  await dialog(page).getByRole('button', { name: 'Close' }).last().click();
  await expect(dialog(page)).toBeHidden();
});
