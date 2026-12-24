import { test, expect } from './_helpers/reaper.js';
import { openSessionViaPost } from './_helpers/sessions.js';

// A file named in the homepage's Assistant box is a link, and opens that file in
// a new browser tab. The session, its chat and its files are real; only the
// answer to "which session is the Assistant?" is stubbed, so no model runs.

const FILE = '.swe-swe/docs/AGENTS.md'; // the server writes it into every workspace

test('a file name in the homepage chat opens the file in a new tab', async ({ page, context }) => {
  const uuid = await openSessionViaPost(page, { assistant: 'opencode', session: 'chat' });
  // The session starts when its page connects; leaving sooner starts nothing.
  await page.waitForFunction(() => window.terminalUI?._agentChatAvailable === true, null, { timeout: 90_000 });
  const chatPath = `/proxy/${uuid}/agentchat/`;
  await page.route('**/api/homepage/assistant', (r) => r.fulfill({ json: {
    uuid, chatPath, url: `/session/${uuid}?assistant=opencode&session=chat`, repo: '/workspace', agent: 'opencode', available: true,
  } }));
  await page.goto('/');
  await expect(page.locator('#homepage-assistant')).toHaveAttribute('data-state', 'running', { timeout: 90_000 });
  await expect(page.frameLocator('.assistant-chat__frame').locator('#chat-input')).toBeEnabled({ timeout: 30_000 });
  await expect(async () => {
    const res = await page.request.post(`${chatPath}mcp`, {
      headers: { Accept: 'application/json, text/event-stream' },
      data: { jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name: 'send_progress', arguments: { text: `The notes are in ${FILE} now.` } } },
    });
    expect(await res.text()).toContain('"result"');
  }).toPass({ timeout: 90_000 });

  for (const [name, width, height] of [['desktop', 1440, 900], ['phone', 390, 844]]) {
    await page.setViewportSize({ width, height });
    await page.goto('/');
    const link = page.frameLocator('.assistant-chat__frame').locator('#messages a', { hasText: FILE });
    await expect(link, name).toBeVisible({ timeout: 30_000 });
    if (process.env.E2E_SHOTS) await page.screenshot({ path: `${process.env.E2E_SHOTS}/${name}-link.png` });
    const [tab] = await Promise.all([context.waitForEvent('page', { timeout: 10_000 }), link.click()]);
    await tab.setViewportSize({ width, height });
    await expect(tab.locator('body'), name).toContainText('swe-swe', { timeout: 20_000 });
    expect(new URL(tab.url()).pathname, name).toBe(`/proxy/${uuid}/files/${FILE}`);
    if (process.env.E2E_SHOTS) await tab.screenshot({ path: `${process.env.E2E_SHOTS}/${name}-file.png` });
    await tab.close();
    await expect(page.locator('#homepage-assistant'), 'the homepage stays').toHaveAttribute('data-state', 'running');
  }
});
