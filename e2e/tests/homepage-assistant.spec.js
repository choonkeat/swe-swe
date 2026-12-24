import { test, expect } from '@playwright/test';

// The homepage's Assistant box in a real browser. The server's answers are
// stubbed, so no agent runs and no session is created: these are about what
// the page shows and what it sends.

const REPOS = {
  workspaceRemoteURL: 'git@github.com:me/box.git', workspaceBranch: 'main',
  repos: [
    { path: '/repos/a/workspace', dirName: 'a', remoteURL: '', branch: 'main' },
    { path: '/repos/b/workspace', dirName: 'b', remoteURL: 'git@github.com:me/bee.git', branch: 'fix/login' },
  ],
};
const RUNNING = { uuid: 'stub', url: '/session/stub?assistant=claude&session=chat', chatPath: '/proxy/stub/agentchat/' };

const STARTER_PAGE = `<button id="send">Send</button><script>
  parent.postMessage({type:'agent-chat-starter-ready'}, '*');
  parent.postMessage({type:'agent-chat-starter-height', height:80}, '*');
  send.onclick = () => parent.postMessage({type:'agent-chat-starter-send', text:'hi'}, '*');
</script>`;
const CHAT_PAGE = '<textarea id="draft"></textarea>';

test.setTimeout(60_000);

// found: what GET /api/homepage/assistant answers. Returns what the page sent.
async function stub(page, { found = {}, repos = REPOS } = {}) {
  const w = { sends: [], repos, chatLoads: 0 };
  const html = (body) => ({ contentType: 'text/html', body });
  await page.route('**/proxy/starter/agentchat/**', (r) => r.fulfill(html(STARTER_PAGE)));
  await page.route('**/proxy/stub/agentchat/**', (r) => {
    if (r.request().isNavigationRequest()) w.chatLoads++;
    return r.fulfill(html(CHAT_PAGE));
  });
  await page.route('**/api/repos', (r) => (w.repos ? r.fulfill({ json: w.repos }) : r.fulfill({ status: 500 })));
  await page.route('**/api/homepage/assistant/starter', (r) => r.fulfill({ json: { chatPath: '/proxy/starter/agentchat/' } }));
  await page.route('**/api/homepage/assistant', (r) => {
    if (r.request().method() === 'GET') return r.fulfill({ json: found });
    w.sends.push(r.request().postDataJSON());
    return r.fulfill({ json: RUNNING });
  });
  return w;
}

const box = (page) => page.locator('#homepage-assistant');
const repoMenu = (page) => page.locator('[data-assistant="repo-select"]');
const EXPECT = { timeout: 10_000 };

test.describe('repo menu', () => {
  test('lists repos, remembers the pick, sends it, and hides while running', async ({ page }) => {
    const w = await stub(page);
    await page.goto('/');
    await expect(repoMenu(page)).toBeVisible(EXPECT);
    await expect(repoMenu(page).locator('option')).toHaveText(['me/box', 'a', 'me/bee @ fix/login']);
    await expect(repoMenu(page)).toHaveValue('');

    await repoMenu(page).selectOption('/repos/b/workspace');
    await page.reload();
    await expect(repoMenu(page)).toHaveValue('/repos/b/workspace', EXPECT);

    await page.frameLocator('.assistant-chat__frame').locator('#send').click();
    await expect(box(page)).toHaveAttribute('data-state', 'running', EXPECT);
    expect(w.sends).toHaveLength(1);
    expect(w.sends[0]).toMatchObject({ text: 'hi', repo: '/repos/b/workspace' });
    await expect(repoMenu(page)).toBeHidden();

    // Sent from here, so it is now the most recently used one.
    await page.reload();
    await expect(repoMenu(page).locator('option')).toHaveText(['me/box', 'me/bee @ fix/login', 'a'], EXPECT);
  });

  test('a remembered repo that is gone falls back to the default workspace', async ({ page }) => {
    const w = await stub(page);
    await page.goto('/');
    await repoMenu(page).selectOption('/repos/b/workspace');
    w.repos = { ...REPOS, repos: REPOS.repos.slice(0, 1) };
    await page.reload();
    await expect(repoMenu(page)).toBeVisible(EXPECT);
    await expect(repoMenu(page)).toHaveValue('');
  });

  test('without a repo list the menu says where Send will go; with one repo there is none', async ({ page }) => {
    const w = await stub(page, { repos: null });
    await page.goto('/');
    await expect(repoMenu(page).locator('option')).toHaveText(['Default workspace'], EXPECT);
    await expect(repoMenu(page)).toBeVisible();
    w.repos = { ...REPOS, repos: [] };
    await page.reload();
    await expect(repoMenu(page).locator('option')).toHaveText(['me/box'], EXPECT);
    await expect(repoMenu(page)).toBeHidden();
  });

  test('the header fits a 390px phone', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await stub(page);
    await page.goto('/');
    await expect(repoMenu(page)).toBeVisible(EXPECT);
    await repoMenu(page).selectOption('/repos/b/workspace');
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(390);
    const title = await box(page).locator('h2').boundingBox();
    const collapse = await page.locator('[data-assistant="collapse"]').boundingBox();
    expect(Math.abs(title.y - collapse.y), 'title and Collapse share a row').toBeLessThan(10);
    expect((await repoMenu(page).boundingBox()).width, 'the repo name is readable').toBeGreaterThan(180);
  });
});
