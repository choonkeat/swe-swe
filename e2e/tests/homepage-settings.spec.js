import { test, expect } from './_helpers/reaper.js';
import { openSessionViaPost } from './_helpers/sessions.js';

// The homepage's Settings window: one section at a time, and your name and
// icon, which every session in this browser then uses.

const panel = (page) => page.locator('#settings-dialog-overlay');
const openPane = (page) => panel(page).locator('.settings-panel__pane:visible');

async function openShell(page) {
  await openSessionViaPost(page, { assistant: 'shell', session: 'terminal' });
  await page.locator('.terminal-ui__terminal').waitFor({ timeout: 30_000 });
}

test('shows one section at a time and closes three ways', async ({ page }) => {
  await page.goto('/');
  await page.locator('#settings-btn').click();
  await expect(openPane(page)).toHaveAttribute('data-pane', 'profile');
  for (const [label, pane, inside] of [
    ['Appearance', 'appearance', '#color-presets'],
    ['Team portal', 'team', '#portal-name'],
    ['Tunnel secrets', 'tunnel', '#server-tunnel-pane textarea'],
    ['Environment variables', 'env', '#server-env-pane textarea'],
    ['Profile', 'profile', '#settings-username'],
  ]) {
    await panel(page).getByRole('tab', { name: label }).click();
    await expect(openPane(page)).toHaveCount(1);
    await expect(openPane(page)).toHaveAttribute('data-pane', pane);
    await expect(page.locator(inside)).toBeVisible();
    await expect(page.locator('#server-shutdown-btn')).toBeInViewport({ ratio: 1 });
  }
  const closers = [
    () => page.keyboard.press('Escape'),
    () => panel(page).getByRole('button', { name: 'Close', exact: true }).click(),
    () => page.mouse.click(5, 5),
  ];
  for (const close of closers) {
    await close();
    await expect(panel(page)).toBeHidden();
    await page.locator('#settings-btn').click();
    await expect(panel(page)).toBeVisible();
  }
});

test('on a phone every section fits and the bottom bar stays in view', async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 667 });
  for (const pane of ['profile', 'appearance', 'team', 'tunnel', 'env']) {
    await page.goto('/#settings/' + pane);
    await expect(openPane(page)).toHaveAttribute('data-pane', pane);
    await expect(page.locator('#server-shutdown-btn')).toBeInViewport({ ratio: 1 });
    const extra = await openPane(page).evaluate((el) => el.scrollWidth - el.clientWidth);
    expect(extra, pane + ' is wider than the screen').toBeLessThanOrEqual(0);
  }
});

test('a session follows the name and icon set on the homepage', async ({ page }) => {
  await openShell(page);
  await page.locator('settings-gear button').first().click();
  await expect(page.locator('#settings-you-name')).toHaveText(/^User\d+$/);
  await expect(page.locator('#settings-username')).toHaveCount(0);
  const [home] = await Promise.all([
    page.context().waitForEvent('page'),
    page.locator('#settings-you-change').click(),
  ]);
  const name = home.locator('#settings-username');
  await expect(name).toBeFocused();
  await expect(name).toHaveValue(''); // the made-up name is not offered back
  await home.locator('#settings-profile-save').click();
  await expect(home.locator('#settings-profile-status')).toHaveText('Name cannot be empty');
  await name.fill('Ann');
  await home.locator('#settings-icon-kind [data-kind="emoji"]').click();
  await home.locator('#settings-icon-choices button').nth(1).click();
  await home.locator('#settings-profile-save').click();
  await expect(home.locator('#settings-profile-status')).toHaveText('Saved.');

  await expect(page.locator('#settings-you-name')).toHaveText('Ann');
  await expect(page.locator('#settings-you-icon')).toHaveText('\u{1F419}');

  // Closing without saving keeps what was saved.
  await name.fill('Someone else');
  await home.keyboard.press('Escape');
  await home.locator('#settings-btn').click();
  await expect(name).toHaveValue('Ann');
  await home.close();
});

test('a share-link guest, who has no homepage, sets a name in the session', async ({ page, browser, baseURL }) => {
  await openShell(page);
  const id = new URL(page.url()).pathname.split('/')[2];
  let share;
  await expect(async () => { // the session starts a moment after its page
    const answer = await page.request.post(`/api/session/${id}/share`);
    expect(answer.ok()).toBe(true);
    share = await answer.json();
  }).toPass({ timeout: 20_000 });
  const context = await browser.newContext({ baseURL, storageState: { cookies: [], origins: [] } });
  const guest = await context.newPage();
  const link = new URL(share.url);
  await guest.goto(link.pathname + link.search);
  await guest.locator('input[type="password"]').fill(share.password);
  await guest.locator('button[type="submit"]').click();
  await guest.locator('.terminal-ui__terminal').waitFor({ timeout: 30_000 });
  await guest.locator('settings-gear button').first().click();
  await guest.locator('#settings-you-change').click();
  await guest.locator('#settings-username').fill('Visitor');
  await guest.locator('#settings-profile-save').click();
  await expect(guest.locator('#settings-profile-status')).toHaveText('Saved.');
  await guest.locator('.settings-panel__nav-item[data-tab="session"]').click();
  await expect(guest.locator('#settings-you-name')).toHaveText('Visitor');
  await context.close();
});
