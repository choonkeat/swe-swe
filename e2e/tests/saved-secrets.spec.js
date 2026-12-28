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
  const left = await page.evaluate(() => Object.keys(localStorage).filter((k) => /creds|signing|env:|tunnel/.test(k)));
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
