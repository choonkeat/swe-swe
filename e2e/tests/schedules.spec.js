import { execFileSync, execSync } from 'child_process';
import { test, expect } from './_helpers/reaper.js';

// The homepage's Scheduled list. Jobs are files that agents write, so the test
// writes them in the container the same way.

test.use({ timezoneId: 'Asia/Singapore' });

const DIR = '/home/app/.swe-swe/schedules';

function inContainer(script) {
  const name = execSync('docker ps --format "{{.Names}}" | grep e2e | grep swe-swe | grep -v -e traefik -e portal | head -1').toString().trim();
  if (!name) throw new Error('No e2e swe-swe container found');
  return execFileSync('docker', ['exec', '-u', 'app', name, 'sh', '-c', script]).toString();
}

function writeJob(name, fields) {
  const job = { prompt: 'say hi', repoPath: '/workspace', cron: '0 6 * * *', timeZone: 'Asia/Singapore', ...fields };
  inContainer(`mkdir -p ${DIR}/jobs && printf %s '${JSON.stringify(job)}' > ${DIR}/jobs/${name}.json`);
}

const card = (page, name) => page.locator(`[data-schedule="${name}"]`);

const clear = () => inContainer(`rm -rf ${DIR}/jobs/* ${DIR}/runs/* ${DIR}/status/*`);
test.beforeEach(clear);
test.afterEach(clear);

test('no jobs, no list', async ({ page }) => {
  const answered = page.waitForResponse('**/api/schedules');
  await page.goto('/');
  expect((await answered).ok()).toBe(true);
  await expect(page.locator('#schedules')).toBeHidden();
});

test('a job can be paused, resumed and deleted', async ({ page }) => {
  writeJob('feed', {});
  await page.goto('/');
  const feed = card(page, 'feed');
  await expect(feed).toContainText(/Next run: (today|tomorrow) 06:00 GMT\+8/);
  await expect(feed).toContainText('Last run: none yet');
  await expect(feed.locator('.session-card__repo-text')).toHaveText(/^feed \S*(workspace|@)/);
  await expect(feed).not.toHaveClass(/schedule--red/);

  await feed.getByRole('button', { name: 'Pause' }).click();
  await expect(feed).toContainText('Next run: paused');
  expect(JSON.parse(inContainer(`cat ${DIR}/jobs/feed.json`))).toMatchObject({ paused: true, prompt: 'say hi' });
  await feed.getByRole('button', { name: 'Resume' }).click();
  await expect(feed).toContainText(/Next run: (today|tomorrow)/);

  page.once('dialog', (d) => d.dismiss());
  await feed.getByRole('button', { name: 'Delete' }).click();
  await expect(feed).toBeVisible();
  page.once('dialog', (d) => d.accept());
  await feed.getByRole('button', { name: 'Delete' }).click();
  await expect(page.locator('#schedules')).toBeHidden();
  expect(inContainer(`ls ${DIR}/jobs`)).toBe('');
});

test('a job file with a mistake is shown in red, and says what is wrong', async ({ page }) => {
  writeJob('broken', { cron: '6am' });
  writeJob('fine', {});
  await page.goto('/');
  await expect(card(page, 'broken')).toHaveClass(/schedule--red/);
  await expect(card(page, 'broken')).toContainText('"6am" is not 5 fields');
  await expect(card(page, 'broken').getByRole('button', { name: 'Run now' })).toHaveCount(0);
  await expect(card(page, 'fine')).not.toHaveClass(/schedule--red/);
});

test('run now: the run shows, also why it cannot start', async ({ page }) => {
  writeJob('feed', { repoPath: '/no/such/folder' });
  await page.goto('/');
  // Refused until the server has taken up running jobs, 5 seconds after its start.
  await expect(async () => {
    await card(page, 'feed').getByRole('button', { name: 'Run now' }).click();
    await expect(card(page, 'feed')).toContainText('Last run: today', { timeout: 2000 });
  }).toPass({ timeout: 20_000 });
  await expect(card(page, 'feed')).toContainText('There is no folder /no/such/folder', { ignoreCase: true, timeout: 20_000 });
});

test('fits a phone', async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 667 });
  writeJob('a-job-with-quite-a-long-name-that-goes-on', { repoPath: '/repos/a-very-long-folder-name/with-more-below-it/workspace', model: 'claude-opus-5-6' });
  await page.goto('/');
  await expect(page.locator('[data-schedule]')).toHaveCount(1);
  expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)).toBeLessThanOrEqual(0);
});

test('a job with one run says so', async ({ page }) => {
  writeJob('once', { maxRuns: 1 });
  await page.goto('/');
  await expect(card(page, 'once')).toContainText(/Next run: (today|tomorrow) 06:00 GMT\+8 - the last one/);
});
