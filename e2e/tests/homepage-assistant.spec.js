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

// Session cards as the server renders them, without any session behind them.
// A live-sessions poll would mark unknown cards as ended, so it says nothing.
async function setCards(page, n) {
  await page.evaluate((count) => {
    document.querySelector('.sessions-list').innerHTML = Array.from({ length: count }, (_, i) => `
      <div class="session-card"><div class="session-card__top"><div class="session-card__info">
        <div class="session-card__repo"><span class="session-card__repo-text">Session ${i + 1} with quite a long name me/box@main</span></div>
      </div><span class="agent-badge">claude</span></div>
      <div class="session-card__summary">Agent: a long line about what it is doing right now, and more</div>
      <div class="session-card__meta"><span class="session-card__meta-item">1 active</span></div>
      <div class="session-card__actions"><a class="btn-join"><span>Join Session</span></a><button class="btn-end">End</button></div></div>`).join('');
  }, n);
}

const rect = (locator) => locator.boundingBox();

test.describe('beside the sessions', () => {
  const open = async (page, w, h, found = RUNNING) => {
    await page.setViewportSize({ width: w, height: h });
    const stubbed = await stub(page, { found });
    await page.goto('/');
    await expect(box(page)).toHaveAttribute('data-state', found.uuid ? 'running' : 'starter', EXPECT);
    return stubbed;
  };
  const cards = (page) => page.locator('.sessions-list .session-card');
  const newSession = (page) => page.locator('#btn-new-session');

  for (const [name, w, h] of [['iPad landscape', 1180, 750], ['small iPad landscape', 1024, 700], ['desktop', 1440, 900]]) {
    test(`${name}: two thirds, a column of cards, the rest three across below`, async ({ page }) => {
      await open(page, w, h);
      for (const n of [0, 1, 2, 7]) {
        await setCards(page, n);
        const chat = await rect(box(page));
        const button = await rect(newSession(page));
        const title = await rect(page.getByRole('heading', { name: 'Active Sessions' }));
        const layout = await rect(page.locator('.assistant-layout'));
        expect(chat.width / layout.width, `${n} cards`).toBeGreaterThan(0.63);
        expect(chat.width / layout.width, `${n} cards`).toBeLessThan(0.68);
        expect(title.x).toBeGreaterThan(chat.x + chat.width);
        expect(title.height, 'title on one line').toBeLessThan(40);
        expect(button.height, 'button on one line').toBeLessThan(50);
        expect(button.y).toBeGreaterThanOrEqual(chat.y - 1);
        expect(button.y).toBeLessThan(chat.y + 30);
        expect(chat.height, `${n} cards: the chat keeps its size`).toBeLessThan(560);
        expect(chat.height).toBeGreaterThan(400);
        for (let i = 0; i < n; i++) {
          const c = await rect(cards(page).nth(i));
          if (i < 2) {
            expect(c.x, `card ${i} is beside the chat`).toBeGreaterThan(chat.x + chat.width);
            expect(c.y + c.height).toBeLessThanOrEqual(chat.y + chat.height + 1);
          } else {
            expect(c.y, `card ${i} is below the chat`).toBeGreaterThan(chat.y + chat.height);
            const col = Math.round((c.x - layout.x) / (layout.width / 3));
            expect(col, `card ${i} is in reading order`).toBe((i - 2) % 3);
          }
          expect(c.height, 'cards are not stretched').toBeLessThan(260);
        }
        expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(w);
      }
    });
  }

  for (const [name, w, h] of [['phone', 390, 844], ['iPad portrait', 820, 1180], ['large iPad portrait', 1024, 1366]]) {
    test(`${name}: full width, sessions below`, async ({ page }) => {
      await open(page, w, h);
      await setCards(page, 3);
      const chat = await rect(box(page));
      expect(chat.width).toBe(w - 32);
      expect((await rect(newSession(page))).y).toBeGreaterThan(chat.y + chat.height);
    });
  }

  test('the small text box and a collapsed chat stay full width', async ({ page }) => {
    await open(page, 1180, 750, {});
    await setCards(page, 3);
    expect((await rect(box(page))).width).toBe(1148);
    await page.unroute('**/api/homepage/assistant');
    await open(page, 1180, 750);
    await setCards(page, 3);
    await page.locator('[data-assistant="collapse"]').click();
    const chat = await rect(box(page));
    expect(chat.width).toBe(1148);
    expect((await rect(newSession(page))).y).toBeGreaterThan(chat.y + chat.height);
  });

  test('changing the layout keeps the chat and a half-typed message; teammates stay below', async ({ page }) => {
    const w = await open(page, 1180, 750);
    await setCards(page, 1);
    await page.evaluate(() => { document.getElementById('team-sessions').hidden = false; });
    const draft = page.frameLocator('.assistant-chat__frame').locator('#draft');
    await draft.fill('half a thought');
    await page.setViewportSize({ width: 820, height: 1180 });
    await page.setViewportSize({ width: 1180, height: 750 });
    await page.locator('[data-assistant="collapse"]').click();
    await page.locator('[data-assistant="collapse"]').click();
    await expect(draft).toHaveValue('half a thought');
    expect(w.chatLoads).toBe(1);
    const chat = await rect(box(page));
    const frame = await rect(page.locator('.assistant-chat__frame'));
    expect(chat.y + chat.height - frame.y - frame.height, 'the chat fills its box').toBeLessThan(3);
    const team = await rect(page.locator('#team-sessions'));
    expect(team.y).toBeGreaterThan(chat.y + chat.height);
    expect(team.width).toBe(1148);
  });

  test('a first Send moves to the split, and the replaced session list keeps it', async ({ page }) => {
    await open(page, 1180, 750, {});
    const listReplaced = page.evaluate(() => new Promise((done) => {
      const old = document.querySelector('.sessions-list');
      new MutationObserver(() => old.isConnected || done(true)).observe(document.body, { childList: true, subtree: true });
    }));
    await page.frameLocator('.assistant-chat__frame').locator('#send').click();
    await expect(box(page)).toHaveAttribute('data-state', 'running', EXPECT);
    await listReplaced;
    await setCards(page, 1);
    const chat = await rect(box(page));
    expect(chat.width).toBeLessThan(800);
    expect((await rect(cards(page).first())).x).toBeGreaterThan(chat.x + chat.width);
  });
});

test.describe('Open session', () => {
  test('opens a new browser tab, says so with the double arrow, and fits a phone', async ({ page, context }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await stub(page, { found: RUNNING });
    await context.route('**/session/stub**', (r) => r.fulfill({ contentType: 'text/html', body: 'the session' }));
    await page.goto('/');
    const link = page.locator('[data-assistant="open"]');
    await expect(link).toBeVisible(EXPECT);
    await expect(link).toHaveText('Open session');
    await expect(link).toHaveAttribute('rel', 'noopener');
    await expect(link.locator('svg')).toBeVisible();
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(390);
    const title = await rect(box(page).locator('h2'));
    const collapse = await rect(page.locator('[data-assistant="collapse"]'));
    expect(Math.abs(title.y + title.height / 2 - collapse.y - collapse.height / 2), 'one row').toBeLessThan(5);
    const [tab] = await Promise.all([context.waitForEvent('page'), link.click()]);
    await expect(tab.locator('body')).toHaveText('the session', EXPECT);
    await expect(box(page), 'the homepage stays').toBeVisible();
  });
});

test.describe('Collapse button', () => {
  test('is a chevron: up when open, down when collapsed, also after a reload', async ({ page }) => {
    await stub(page, { found: RUNNING });
    await page.goto('/');
    const button = page.locator('[data-assistant="collapse"]');
    const shows = async (word, expanded, tipIsUp) => {
      await expect(button).toHaveAttribute('aria-label', word, EXPECT);
      await expect(button).toHaveAttribute('title', word);
      await expect(button).toHaveAttribute('aria-expanded', expanded);
      await expect(button).toHaveText('');
      // Where the chevron's middle point is on screen, against its ends.
      await expect.poll(() => button.locator('path').evaluate((p) => {
        const at = (len) => p.getPointAtLength(len).matrixTransform(p.getScreenCTM()).y;
        return at(p.getTotalLength() / 2) < at(0);
      })).toBe(tipIsUp);
    };
    await expect(button).toBeVisible(EXPECT);
    await shows('Collapse', 'true', true);
    await button.click();
    await shows('Expand', 'false', false);
    await page.reload();
    await expect(button).toBeVisible(EXPECT);
    await shows('Expand', 'false', false);
    await button.click();
    await shows('Collapse', 'true', true);
  });

  test('matches the arrows of the menus: same size, in one line on a phone', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await stub(page);
    await page.goto('/');
    await expect(repoMenu(page)).toBeVisible(EXPECT);
    const icon = await rect(page.locator('[data-assistant="collapse"] svg'));
    // The menu that ends the row: the agent menu, or the repo menu without one.
    const arrows = await page.locator('.assistant-chat__agent:not([hidden])').evaluateAll((labels) => labels.map((label) => {
      const arrow = getComputedStyle(label, '::after');
      return {
        browserArrow: getComputedStyle(label.querySelector('select')).appearance,
        width: parseFloat(arrow.width), height: parseFloat(arrow.height),
        middle: label.getBoundingClientRect().right - parseFloat(arrow.right) - parseFloat(arrow.width) / 2,
      };
    }));
    for (const a of arrows) expect(a).toMatchObject({ browserArrow: 'none', width: icon.width, height: icon.height });
    expect(Math.abs(arrows.at(-1).middle - icon.x - icon.width / 2)).toBeLessThanOrEqual(1);
  });

  test('is as tall as its neighbours, yet easy to tap on a touch screen', async ({ browser }) => {
    const { storageState, baseURL } = test.info().project.use;
    for (const hasTouch of [true, false]) {
      const context = await browser.newContext({ storageState, baseURL, viewport: { width: 390, height: 844 }, hasTouch, isMobile: hasTouch });
      const page = await context.newPage();
      const height = async (name) => (await rect(page.locator(`[data-assistant="${name}"]`))).height;
      await stub(page);
      await page.goto('/');
      await expect(repoMenu(page)).toBeVisible(EXPECT);
      expect([await height('collapse'), await height('repo-select')]).toEqual([30, 30]);
      await page.unroute('**/api/homepage/assistant');
      await stub(page, { found: RUNNING });
      await page.reload();
      const button = page.locator('[data-assistant="collapse"]');
      await expect(page.locator('[data-assistant="open"]')).toBeVisible(EXPECT);
      expect([await height('collapse'), await height('open')]).toEqual([30, 30]);
      if (hasTouch) {
        // A finger landing 6px above or below the button still hits it.
        const r = await rect(button);
        await page.touchscreen.tap(r.x + r.width / 2, r.y - 6);
        await expect(button).toHaveAttribute('aria-expanded', 'false', EXPECT);
        await page.touchscreen.tap(r.x + r.width / 2, r.y + r.height + 6);
        await expect(button).toHaveAttribute('aria-expanded', 'true', EXPECT);
      }
      expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(390);
      await context.close();
    }
  });
});
