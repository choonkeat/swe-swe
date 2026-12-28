import { chromium } from '@playwright/test';
import { test, expect } from './_helpers/reaper.js';

test('Settings lists what this browser remembers, and forgets all of it', async ({ page }) => {
  await page.goto('/');
  await page.evaluate(() => {
    const o = window.location.origin;
    localStorage.setItem('swe-swe-creds:github.com', '{"token":"fake"}');
    localStorage.setItem('swe-swe:signing-key:SHA256:a', '{"pem":"FAKE"}');
    localStorage.setItem('swe-swe-signing:default', '{"privateKey":"FAKE"}');
    localStorage.setItem('swe-swe:signing-trust:' + o + '|1', '{"fingerprint":"SHA256:a"}');
    localStorage.setItem('swe-swe-server-env:' + o, 'E2E_FAKE=1');
    localStorage.setItem('swe-swe-username', 'Ann');
  });
  await page.reload();
  // The leftover second copy goes by itself.
  await expect.poll(() => page.evaluate(() => localStorage.getItem('swe-swe-signing:default'))).toBeNull();

  await page.goto('/#settings/secrets');
  await expect(page.locator('#secrets-list li')).toHaveText(['1 git login', '1 signing key', 'Environment variables for all new sessions']);
  if (process.env.SHOT) await page.screenshot({ path: process.env.SHOT });

  page.once('dialog', (d) => d.dismiss());
  await page.click('#secrets-forget');
  await expect(page.locator('#secrets-list li')).toHaveCount(3);

  page.once('dialog', (d) => d.accept());
  await page.click('#secrets-forget');
  await expect(page.locator('#secrets-list li')).toHaveText(['Nothing saved.']);
  await expect(page.locator('#secrets-forget')).toBeDisabled();
  const left = await page.evaluate(() => Object.keys(localStorage).filter((k) => /creds|signing|env:|tunnel|enc:/.test(k)));
  expect(left).toEqual([]);
  expect(await page.evaluate(() => localStorage.getItem('swe-swe-username'))).toBe('Ann');

  // The other sections agree that nothing is saved.
  await page.click('[data-tab="env"]');
  await expect(page.locator('#server-env-pane textarea')).toBeVisible();
  await expect(page.locator('#server-env-pane textarea')).toHaveValue('');

  // Leave no variable behind for the sessions of other tests.
  await page.click('#server-env-pane .settings-env__apply');
  await expect(page.locator('#server-env-pane .settings-env__status')).toContainText('0 variables');
});

// The test server is plain http, where browsers do not encrypt, so this one
// starts a browser that treats the address as https.
test('secrets are encrypted by themselves, survive a changed password, and still work', async ({ baseURL, storageState, page }) => {
  await page.goto('/#settings/secrets');
  const plain = await page.evaluate(() => window.isSecureContext);
  if (!plain) await expect(page.locator('#secrets-protection')).toContainText('Not encrypted');

  const browser = await chromium.launch({
    executablePath: process.env.CHROMIUM_BIN || '/usr/bin/chromium',
    args: ['--no-sandbox', '--disable-gpu', `--unsafely-treat-insecure-origin-as-secure=${new URL(baseURL).origin}`],
  });
  try {
    const context = await browser.newContext({ baseURL, storageState, ignoreHTTPSErrors: true });
    const tab = await context.newPage();
    const disk = () => tab.evaluate(() => JSON.stringify(localStorage));
    await tab.goto('/');
    await tab.evaluate(() => {
      localStorage.setItem('swe-swe-creds:github.com', '{"username":"ann","token":"FAKE-TOKEN"}');
      localStorage.setItem('swe-swe-server-env:' + window.location.origin, 'E2E_FAKE=VALUE');
    });

    // What was saved before is encrypted on the next load, and still used.
    await tab.reload();
    await expect.poll(disk).not.toMatch(/FAKE-TOKEN|E2E_FAKE/);
    await expect(tab.locator('#server-env-pane .settings-env__status')).toContainText('1 variable');
    await tab.goto('/#settings/secrets');
    await expect(tab.locator('#secrets-protection')).toContainText('Encrypted.');
    await expect(tab.locator('#secrets-list li')).toHaveText(['1 git login', 'Environment variables for all new sessions']);
    if (process.env.SHOT) await tab.screenshot({ path: process.env.SHOT });

    // The same for what is saved from now on, also after a reload.
    await tab.click('[data-tab="env"]');
    await tab.click('#server-env-pane .settings-env__edit');
    await tab.fill('#server-env-pane textarea', 'E2E_NEW=VALUE');
    await tab.click('#server-env-pane .settings-env__apply');
    await expect(tab.locator('#server-env-pane .settings-env__saved')).toBeVisible();
    await tab.reload();
    await expect.poll(disk).not.toContain('E2E_NEW');
    await expect(tab.locator('#server-env-pane .settings-env__saved')).toBeAttached();
    expect(await tab.evaluate(() => window.sweSecrets.getItem('swe-swe-server-env:' + window.location.origin))).toBe('E2E_NEW=VALUE');

    // As if the login password had been another one when these were saved.
    let earlier = 'the earlier one';
    await context.route('**/api/secret-key', async (route) => {
      const body = route.request().postDataJSON();
      await route.continue({ postData: JSON.stringify({ ...body, password: body.password ? body.password : earlier }) });
    });
    await tab.evaluate(() => Object.keys(localStorage).filter((k) => k.startsWith('swe-swe-enc')).forEach((k) => localStorage.removeItem(k)));
    await tab.evaluate(() => {
      localStorage.setItem('swe-swe-creds:github.com', '{"username":"ann","token":"FAKE-TOKEN"}');
      localStorage.setItem('swe-swe-server-env:' + window.location.origin, 'E2E_FAKE=VALUE');
    });
    await tab.reload();
    await expect.poll(disk).not.toMatch(/FAKE-TOKEN|E2E_FAKE/);
    await context.unroute('**/api/secret-key');
    await tab.goto('/?again#settings/secrets');
    await expect(tab.locator('#secrets-locked-text')).toContainText('2 secrets were saved with an earlier login password');
    // Applying other variables, without remembering them, keeps the locked ones.
    await tab.click('[data-tab="env"]');
    await expect(tab.locator('#server-env-pane .settings-env__status')).toContainText('cannot be read now');
    await tab.fill('#server-env-pane textarea', 'E2E_ONCE=VALUE');
    await tab.click('#server-env-pane .settings-env__apply');
    await expect(tab.locator('#server-env-pane .settings-env__status')).toContainText('1 variable');
    await tab.click('[data-tab="secrets"]');
    await expect(tab.locator('#secrets-locked-text')).toContainText('2 secrets were saved');
    if (process.env.SHOT) await tab.screenshot({ path: process.env.SHOT.replace('.png', '-locked.png') });
    await tab.fill('#secrets-password', 'wrong');
    await tab.click('#secrets-unlock button');
    await expect(tab.locator('#secrets-status')).toHaveText('That password does not fit.');
    await tab.fill('#secrets-password', earlier);
    await tab.click('#secrets-unlock button');
    await expect(tab.locator('#secrets-status')).toHaveText('Got 2 back.');
    await expect(tab.locator('#secrets-locked')).toBeHidden();
    await tab.reload();
    await expect.poll(() => tab.evaluate(async () => {
      await window.sweSecrets.ready;
      return window.sweSecrets.getItem('swe-swe-creds:github.com');
    })).toContain('FAKE-TOKEN');
    expect(await disk()).not.toContain('FAKE-TOKEN');
    await tab.request.post('/api/server/env', { data: { raw: '' } });
  } finally {
    await browser.close();
  }
});
