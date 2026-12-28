import { test, expect } from './_helpers/reaper.js';
import { endSessions, openSessionViaPost } from './_helpers/sessions.js';

// A homepage session card offers "Preview" only while something listens on that
// session's PORT, and the button opens the app itself in a new tab.

let testSessions = [];

test.afterEach(async ({ page }, testInfo) => {
  if (testInfo.status === 'passed' && testSessions.length) {
    await endSessions(page, testSessions);
  }
  testSessions = [];
});

test.setTimeout(90_000);

test('Preview follows the app: absent, appears on start, opens it, goes on stop', async ({ page, context }) => {
  const uuid = await openSessionViaPost(page, { assistant: 'opencode', session: 'terminal' });
  testSessions.push(uuid);
  const port = await (await page.waitForFunction(
    () => window.terminalUI && window.terminalUI.previewPort, null, { timeout: 60_000 })).jsonValue();

  // Shell sessions get no homepage card, so one of those runs the app, on the
  // agent session's PORT.
  testSessions.push(await openSessionViaPost(page, { assistant: 'shell', session: 'terminal' }));
  // First status frame: a line typed before the shell has a prompt is lost.
  await page.waitForFunction(() => window.terminalUI && window.terminalUI.previewPort, null, { timeout: 60_000 });

  const home = await context.newPage();
  const polled = home.waitForResponse('**/api/sessions/live', { timeout: 20_000 });
  await home.goto('/');
  await polled;
  const card = home.locator(`.session-card[data-session-uuid="${uuid}"]`);
  const preview = card.locator('.btn-preview');
  await expect(card.locator('.btn-join')).toBeVisible({ timeout: 10_000 });
  await expect(preview).toBeHidden();

  await page.bringToFront();
  await page.locator('.terminal-ui__terminal').click();
  await page.keyboard.type(
    `node -e "require('http').createServer((q,r)=>r.end('homepage-preview-ok',()=>q.url=='/stop'&&process.exit())).listen(${port})"`);
  await page.keyboard.press('Enter');

  await home.bringToFront();
  await expect(preview).toBeVisible({ timeout: 20_000 });
  if (process.env.E2E_SHOT_DIR) {
    await home.screenshot({ path: `${process.env.E2E_SHOT_DIR}/desktop.png` });
    await home.setViewportSize({ width: 390, height: 844 });
    await home.screenshot({ path: `${process.env.E2E_SHOT_DIR}/phone.png` });
    await home.setViewportSize({ width: 1280, height: 720 });
  }
  const [app] = await Promise.all([context.waitForEvent('page'), preview.click()]);
  await expect(app.locator('body')).toContainText('homepage-preview-ok', { timeout: 20_000 });

  // The same app when that session is the Assistant (box closed).
  const asst = await context.newPage();
  await asst.addInitScript(() => localStorage.setItem('swe-swe-homepage-assistant-collapsed', '1'));
  await asst.route('**/api/homepage/assistant', (r) => r.fulfill({ json: {
    available: true, uuid, url: `/session/${uuid}`, chatPath: `/proxy/${uuid}/agentchat/`, repo: '/workspace', agent: 'opencode' } }));
  await asst.goto('/');
  const [asstApp] = await Promise.all([context.waitForEvent('page'), asst.locator('#assistant-preview').click({ timeout: 20_000 })]);
  await expect(asstApp.locator('body')).toContainText('homepage-preview-ok', { timeout: 20_000 });
  await asstApp.close();
  await asst.close();

  // The fixture app exits after answering /stop.
  await app.goto(new URL('stop', app.url()).href);
  await app.close();
  await expect(preview).toBeHidden({ timeout: 20_000 });
  await expect(card.locator('.btn-join')).toBeVisible({ timeout: 10_000 });
});
