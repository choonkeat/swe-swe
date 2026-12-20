import { test, expect } from '@playwright/test';

const PASSWORD = process.env.SWE_SWE_PASSWORD || 'changeme';

// Opt out of the suite-wide authenticated storageState (playwright.config.js).
// This file tests the login flow itself, so every test must start logged out.
test.use({ storageState: { cookies: [], origins: [] } });

test.describe('Login', () => {
  test('shows login page', async ({ page, baseURL }) => {
    await page.goto('/');
    // Should redirect to login
    await expect(page).toHaveURL(/swe-swe-auth\/login/);
    await expect(page.locator('input[type="password"]')).toBeVisible();
    // Still on the address the visitor opened, not one internal to Docker
    // (Traefik rewrites relative redirects from its auth check).
    expect(new URL(page.url()).origin).toBe(new URL(baseURL).origin);
  });

  test('a deep link comes back after login', async ({ page, baseURL }) => {
    await page.goto('/?e2e=deep-link');
    await expect(page).toHaveURL(/swe-swe-auth\/login/);
    await page.fill('input[type="password"]', PASSWORD);
    await page.click('button[type="submit"]');
    await expect(page).toHaveURL(`${new URL(baseURL).origin}/?e2e=deep-link`);
  });

  test('rejects wrong password', async ({ page }) => {
    await page.goto('/swe-swe-auth/login');
    await page.fill('input[type="password"]', 'wrongpassword');
    await page.click('button[type="submit"]');
    // Should stay on login page with error
    await expect(page).toHaveURL(/swe-swe-auth\/login/);
  });

  test('accepts correct password and redirects to home', async ({ page }) => {
    await page.goto('/swe-swe-auth/login');
    await page.fill('input[type="password"]', PASSWORD);
    await Promise.all([
      page.waitForNavigation(),
      page.click('button[type="submit"]'),
    ]);
    // Should redirect to home page (not back to login)
    const url = page.url();
    expect(url).not.toContain('swe-swe-auth/login');
  });

  test('log out from homepage Settings clears the session', async ({ page }) => {
    // Log in first.
    await page.goto('/swe-swe-auth/login');
    await page.fill('input[type="password"]', PASSWORD);
    await Promise.all([
      page.waitForNavigation(),
      page.click('button[type="submit"]'),
    ]);
    expect(page.url()).not.toContain('swe-swe-auth/login');

    // Open the homepage Settings dialog and click Log out.
    await page.click('#settings-btn');
    await Promise.all([
      page.waitForNavigation(),
      page.click('.settings-logout-btn'),
    ]);

    // Landed on the login page: the cookie was cleared.
    await expect(page).toHaveURL(/swe-swe-auth\/login/);

    // And the session is truly gone: hitting a protected page bounces to login.
    await page.goto('/');
    await expect(page).toHaveURL(/swe-swe-auth\/login/);
  });
});
