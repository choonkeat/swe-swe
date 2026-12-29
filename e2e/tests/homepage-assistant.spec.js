import { test, expect } from '@playwright/test';

// The homepage's Assistant button and box in a real browser. The server's
// answers are stubbed, so no agent runs and no session is created: these are
// about what the page shows and what it sends.

const pair = (repo, name, agent) => ({ repo, dirName: name, remoteURL: `https://example.com/me/${name}.git`, branch: 'main', agent, agentName: agent === 'claude' ? 'Claude' : 'Codex' });
const PAIRS = [pair('/workspace', 'swe-swe', 'claude'), pair('/workspace', 'swe-swe', 'codex'), pair('/repos/reading/workspace', 'reading', 'claude')];
const NONE = { available: true };
const RUNNING = { uuid: 'stub', url: '/session/stub?assistant=claude&session=chat', chatPath: '/proxy/stub/agentchat/', repo: '/workspace', agent: 'claude', available: true };

const STARTER_PAGE = `<body style="margin:0"><textarea id="chat-input"></textarea><button id="btn-voice">Mic</button>
<input type="file" id="file"><button id="send">Send</button><script>
  parent.postMessage({type:'agent-chat-starter-ready'}, '*');
  parent.postMessage({type:'agent-chat-starter-height', height:80}, '*');
  send.onclick = () => parent.postMessage({type:'agent-chat-starter-send', text:document.getElementById('chat-input').value}, '*');
</script>`;
const CHAT_PAGE = '<body style="margin:0;height:100vh;position:relative"><textarea id="chat-input" style="position:absolute;bottom:0;height:40px"></textarea>';

test.setTimeout(60_000);
const EXPECT = { timeout: 10_000 };

// w.found: what GET /api/homepage/assistant answers. w also records requests.
async function stub(page, found = NONE) {
  const w = { found, sends: [], prepares: [], commands: [], ends: [], chatLoads: 0, starterLoads: 0 };
  const html = (body) => ({ contentType: 'text/html', body });
  await page.route('**/proxy/starter/agentchat/**', (r) => {
    if (r.request().isNavigationRequest()) w.starterLoads++;
    return r.fulfill(html(STARTER_PAGE));
  });
  await page.route('**/proxy/stub/agentchat/**', (r) => {
    if (r.request().isNavigationRequest()) w.chatLoads++;
    return r.fulfill(html(CHAT_PAGE));
  });
  await page.route('**/api/homepage/assistant/pairs', (r) => r.fulfill({ json: { pairs: PAIRS } }));
  await page.route('**/api/homepage/assistant/starter', (r) => r.fulfill({ json: { chatPath: '/proxy/starter/agentchat/' } }));
  await page.route('**/api/homepage/assistant/prepare', (r) => {
    w.prepares.push(r.request().postDataJSON());
    w.found = { ...NONE, prepared: true, repo: w.prepares.at(-1).repo, agent: w.prepares.at(-1).assistant };
    return r.fulfill({ status: 204 });
  });
  await page.route('**/api/homepage/assistant/complete', (r) => {
    w.commands.push(r.request().postDataJSON());
    return r.fulfill({ json: { results: [{ v: 'deploy' }] } });
  });
  await page.route('**/api/homepage/assistant', (r) => {
    if (r.request().method() === 'GET') return r.fulfill({ json: w.found });
    w.sends.push(r.request().postDataJSON());
    w.found = RUNNING;
    return r.fulfill({ json: RUNNING });
  });
  await page.route('**/api/session/stub/chatlog', (r) => r.fulfill({ json: { enabled: true, exists: true, path: 'agent-chats/x.md', titled: true } }));
  await page.route('**/api/session/stub/end**', (r) => {
    w.ends.push(new URL(r.request().url()).searchParams.get('chatlog'));
    w.found = NONE;
    return r.fulfill({ status: 202, json: { mode: 'commit' } });
  });
  return w;
}

const box = (page) => page.locator('#homepage-assistant');
const button = (page) => page.locator('#btn-assistant');
const newSession = (page) => page.locator('#btn-new-session');
const combo = (page) => page.locator('[data-assistant="pair"]');
const comboInput = (page) => combo(page).locator('input');
const chat = (page) => page.frameLocator('.assistant-chat__frame');
const cards = (page) => page.locator('.sessions-list .session-card');
const dialog = (page) => page.locator('#end-session-dialog-overlay');
const rect = (locator) => locator.boundingBox();
const icon = (page, name, expanded) => Promise.all([
  expect(button(page)).toHaveAttribute('data-icon', name, EXPECT),
  expect(button(page)).toHaveAttribute('aria-expanded', String(expanded), EXPECT),
  expect(button(page).locator('path:visible')).toHaveClass('btn-assistant__' + name, EXPECT),
]);
const state = (page, name) => expect(box(page)).toHaveAttribute('data-state', name, EXPECT);

async function open(page, found = NONE, size = [1440, 900]) {
  await page.setViewportSize({ width: size[0], height: size[1] });
  const w = await stub(page, found);
  await page.goto('/');
  if (!found.uuid) await button(page).click(EXPECT);
  await state(page, found.uuid ? 'running' : 'starter');
  return w;
}

// Session cards as the server renders them, without any session behind them.
async function setCards(page, n) {
  await page.evaluate((count) => {
    document.querySelector('.sessions-list').innerHTML = Array.from({ length: count }, (_, i) => `
      <div class="session-card"><div class="session-card__top"><div class="session-card__info">
        <div class="session-card__repo"><span class="session-card__repo-text">Session ${i + 1} with quite a long name me/box@main</span></div>
      </div><span class="agent-badge">claude</span></div>
      <div class="session-card__summary">Agent: a long line about what it is doing right now, and more</div>
      <div class="session-card__meta"><span class="session-card__meta-item">1 active</span></div>
      <div class="session-card__actions"><a class="btn-join"><span class="btn-join__label"><svg viewBox="0 0 24 24"></svg>Join <span class="btn-join__ending-word">Ending </span>Session</span></a>
      <a class="btn-preview"${i % 2 ? ' hidden' : ''}>Preview<svg viewBox="0 0 24 24"></svg></a><button class="btn-end">End</button></div></div>`).join('');
  }, n);
}

test.describe('the button', () => {
  test('is not there without a working pair', async ({ page }) => {
    const w = await stub(page, {});
    await page.goto('/');
    await page.waitForResponse('**/api/homepage/assistant');
    await expect(button(page)).toBeHidden();
    await expect(newSession(page)).toBeVisible();
    w.found = NONE; // the first agent replied: no reload needed
    await expect(button(page)).toBeVisible(EXPECT);
  });

  test('down expands, up collapses, also with no Assistant yet', async ({ page }) => {
    const w = await stub(page);
    await page.goto('/');
    await expect(button(page)).toBeVisible(EXPECT);
    await icon(page, 'down', false);
    await expect(button(page)).toHaveAccessibleName('Expand Assistant');
    await expect(box(page)).toBeHidden();
    expect(w.starterLoads).toBe(0);
    await button(page).click();
    await state(page, 'starter');
    await icon(page, 'up', true);
    await expect(button(page)).toHaveAccessibleName('Collapse Assistant');
    await expect(page.locator('[data-assistant="end"]')).toBeHidden();
    await button(page).click();
    await icon(page, 'down', false);
    expect(w.prepares).toEqual([]);
  });

  test('a running Assistant is a down chevron while hidden, also after a reload', async ({ page }) => {
    const w = await open(page, RUNNING);
    await icon(page, 'up', true);
    await chat(page).locator('#chat-input').fill('half a thought');
    await button(page).click();
    await icon(page, 'down', false);
    await expect(button(page)).toHaveAccessibleName('Expand Assistant');
    await expect(box(page)).toBeHidden();
    await button(page).click();
    await expect(chat(page).locator('#chat-input')).toHaveValue('half a thought');
    expect(w.chatLoads).toBe(1);
    await button(page).click();
    await page.reload();
    await icon(page, 'down', false);
    await button(page).click();
    await state(page, 'running');
  });
});

test.describe('opening puts the cursor in the text box', () => {
  const input = (page) => chat(page).locator('#chat-input');
  // Real keys, as they go wherever the browser has its focus.
  const types = async (page, text) => {
    await expect(input(page)).toBeFocused(EXPECT);
    await page.keyboard.type(text);
    await expect(input(page)).toHaveValue(text);
  };
  // As agent-chat does: disabled until it has connected.
  const slowChat = (page, ms) => page.route('**/proxy/stub/agentchat/**', (r) => r.fulfill({
    contentType: 'text/html',
    body: `<textarea id="chat-input" disabled></textarea><script>setTimeout(() => { document.getElementById('chat-input').disabled = false; }, ${ms})</script>`,
  }));
  const reloadClosed = async (page) => {
    await button(page).click();
    await icon(page, 'down', false);
    await page.reload();
    await icon(page, 'down', false);
  };

  test('before the first message, after Send, and when opened again', async ({ page }) => {
    await open(page);
    await types(page, 'hello');
    // Send from the keyboard, so the cursor is in the frame as with Enter.
    await page.keyboard.press('Tab');
    await chat(page).locator('#send').press('Enter');
    await state(page, 'running');
    await types(page, 'more');
    await button(page).click();
    await expect(box(page)).toBeHidden();
    await button(page).click();
    await expect(input(page)).toBeFocused();
  });

  test('a running one, once it has connected; not on a page load', async ({ page }) => {
    await open(page, RUNNING);
    await page.waitForTimeout(300);
    await expect(input(page)).not.toBeFocused();
    await slowChat(page, 700);
    await reloadClosed(page);
    await button(page).click();
    await types(page, 'hi');
  });

  test('not when the user has gone to another field meanwhile', async ({ page }) => {
    await open(page, RUNNING);
    await slowChat(page, 1500);
    await reloadClosed(page);
    await button(page).click();
    await state(page, 'running');
    await comboInput(page).click();
    await expect(input(page)).toBeEnabled(EXPECT);
    await page.waitForTimeout(200);
    await expect(input(page)).not.toBeFocused();
    await expect(comboInput(page)).toBeFocused();
  });

  test.describe('on a touch screen', () => {
    test.use({ hasTouch: true, isMobile: true });
    test('a field has the focus during the tap, and its letters move over', async ({ page }) => {
      await open(page, RUNNING);
      await slowChat(page, 1500);
      await reloadClosed(page);
      await button(page).evaluate((b) => b.click());
      expect(await page.evaluate(() => document.activeElement.className)).toBe('assistant-chat__keyboard');
      await page.keyboard.type('early ');
      await expect(input(page)).toBeFocused(EXPECT);
      await page.keyboard.type('bird');
      await expect(input(page)).toHaveValue('early bird');
      await expect(page.locator('.assistant-chat__keyboard')).toHaveCount(0);
    });
  });
});

test.describe('the first message', () => {
  test('a letter starts the session quietly; focus does not; Send delivers', async ({ page }) => {
    const w = await open(page);
    const input = chat(page).locator('#chat-input');
    await input.focus();
    await page.waitForTimeout(300);
    expect(w.prepares).toEqual([]);
    await input.pressSequentially('hello');
    await expect.poll(() => w.prepares).toEqual([{ repo: '/workspace', assistant: 'claude' }]);
    await state(page, 'starter');
    await button(page).click(); // unsent draft, box collapsed
    await icon(page, 'down', false);
    await button(page).click();
    await expect(input).toHaveValue('hello');
    await chat(page).locator('#send').click();
    await state(page, 'running');
    expect(w.sends).toEqual([{ text: 'hello', files: [], repo: '/workspace', assistant: 'claude' }]);
    expect(w.prepares).toHaveLength(1);
  });

  for (const [what, act] of [
    ['an upload', (f) => f.locator('#file').setInputFiles({ name: 'a.txt', mimeType: 'text/plain', buffer: Buffer.from('a') })],
    ['the mic', (f) => f.locator('#btn-voice').click()],
  ]) {
    test(`${what} starts it too`, async ({ page }) => {
      const w = await open(page);
      await act(chat(page));
      await expect.poll(() => w.prepares.length).toBe(1);
    });
  }
});

test.describe("the '/' and '@' lists", () => {
  // The frame says how much room its open list needs above the text box.
  const list = (page, px) => chat(page).locator('body').evaluate((_, list) => {
    parent.postMessage({ type: 'agent-chat-starter-height', height: 80, list }, '*');
  }, px);

  test('are asked for the pair in the menu, without starting anything', async ({ page }) => {
    const w = await open(page);
    const answers = () => chat(page).locator('body').evaluate(() => window.answers);
    await chat(page).locator('body').evaluate(() => {
      window.answers = [];
      addEventListener('message', (e) => window.answers.push(e.data));
      parent.postMessage({ type: 'agent-chat-starter-complete', id: 1, trigger: '/', query: 'de' }, '*');
    });
    await expect.poll(answers, EXPECT).toEqual([{ type: 'agent-chat-starter-completions', id: 1, results: [{ v: 'deploy' }] }]);
    expect(w.commands).toEqual([{ repo: '/workspace', assistant: 'claude', trigger: '/', query: 'de' }]);
    expect(w.prepares).toEqual([]);
  });

  for (const size of [[1440, 900], [390, 760]]) {
    test(`the list opens above a text box that stays put at ${size[0]}px`, async ({ page }) => {
      await open(page, NONE, size);
      const frame = page.locator('.assistant-chat__frame');
      await expect.poll(async () => (await rect(frame)).height).toBe(80);
      const before = await rect(frame);
      const pageHeight = () => page.evaluate(() => document.documentElement.scrollHeight);
      const tall = await pageHeight();
      await list(page, 150);
      await expect.poll(async () => (await rect(frame)).height).toBe(230);
      const after = await rect(frame);
      expect(after.y + after.height).toBeCloseTo(before.y + before.height, 0);
      expect(await pageHeight()).toBe(tall);
      // On top of the page, not cut off by the box.
      expect(await page.evaluate(([x, y]) => document.elementFromPoint(x, y)?.className, [after.x + 20, after.y + 5])).toContain('assistant-chat__frame');
      await list(page, 0);
      await expect.poll(async () => (await rect(frame)).height).toBe(80);
    });
  }
});

test.describe('repo / model', () => {
  test('type to filter; before anything is sent it switches without asking', async ({ page }) => {
    const w = await open(page);
    await expect(comboInput(page)).toHaveValue('swe-swe / Claude', EXPECT);
    await comboInput(page).click();
    await expect(combo(page).locator('.option .opt-name')).toHaveText(['swe-swe / Claude', 'swe-swe / Codex', 'reading / Claude']);
    await page.keyboard.type('readi');
    await expect(combo(page).locator('.option')).toHaveCount(1);
    await page.keyboard.press('Escape'); // nothing picked: the choice stands
    await expect(comboInput(page)).toHaveValue('swe-swe / Claude');
    await chat(page).locator('#chat-input').fill('hi');
    await expect.poll(() => w.prepares.length).toBe(1);
    await comboInput(page).click();
    await page.keyboard.type('codex');
    await page.keyboard.press('ArrowDown');
    await page.keyboard.press('Enter');
    await expect.poll(() => w.prepares.at(-1)).toEqual({ repo: '/workspace', assistant: 'codex' });
    await expect(dialog(page)).toBeHidden();
    await expect(chat(page).locator('#chat-input')).toHaveValue('hi');
  });

  test('while running it asks: Cancel puts the old one back, ending gives a fresh box', async ({ page }) => {
    const w = await open(page, RUNNING);
    const pickReading = async () => {
      await comboInput(page).click();
      await combo(page).locator('.option', { hasText: 'reading' }).click();
      await expect(dialog(page)).toBeVisible(EXPECT);
    };
    await pickReading();
    await dialog(page).getByText('Cancel').click();
    await expect(comboInput(page)).toHaveValue('swe-swe / Claude');
    await pickReading();
    await page.keyboard.press('Escape');
    await expect(comboInput(page)).toHaveValue('swe-swe / Claude');
    expect(w.ends).toEqual([]);
    await pickReading();
    await dialog(page).getByText('Commit the log, then end').click();
    await state(page, 'starter');
    expect(w.ends).toEqual(['commit']);
    await expect(comboInput(page)).toHaveValue('reading / Claude');
  });

  test('End in the box', async ({ page }) => {
    const w = await open(page, RUNNING);
    await page.locator('[data-assistant="end"]').click();
    await dialog(page).getByText('End, keep the log').click();
    await state(page, 'starter');
    expect(w.ends).toHaveLength(1);
  });
});

test.describe('layout', () => {
  for (const [name, w, h] of [['iPad landscape', 1180, 750], ['small iPad landscape', 1024, 700], ['desktop', 1440, 900]]) {
    for (const found of [RUNNING, NONE]) {
      test(`${name}, ${found.uuid ? 'running' : 'first message'}: full width with any number of cards, which follow below`, async ({ page }) => {
        const loads = await open(page, found, [w, h]);
        const draft = chat(page).locator('#chat-input');
        await draft.fill('half a thought');
        for (const n of [0, 1, 3, 7]) {
          await setCards(page, n);
          await page.evaluate(() => window.scrollTo(0, 0));
          const at = `${n} cards`;
          const [b, layout, f] = await Promise.all([box(page), page.locator('.assistant-layout'), page.locator('.assistant-chat__frame')].map(rect));
          expect(b.width, at).toBeCloseTo(layout.width, 0);
          expect(f.width, at).toBeGreaterThan(b.width - 4);
          expect(f.y + f.height, `${at}: the text box is on the screen`).toBeLessThanOrEqual(h);
          if (found.uuid) expect(f.height, at).toBeGreaterThan(400);
          else expect(f.height, at).toBe(80);
          for (const x of [page.getByRole('heading', { name: 'Active Sessions' }), button(page), newSession(page)]) {
            const r = await rect(x);
            expect(r.y + r.height, 'one header row above').toBeLessThan(b.y);
          }
          for (let i = 0; i < n; i++) expect((await rect(cards(page).nth(i))).y, `card ${i}`).toBeGreaterThan(b.y + b.height);
          expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(w);
        }
        await expect(draft).toHaveValue('half a thought');
        expect(loads.chatLoads + loads.starterLoads).toBe(1);
      });
    }
  }

  test('phone: buttons, box, title, list; the bar on one line', async ({ page }) => {
    await open(page, RUNNING, [390, 844]);
    await setCards(page, 2);
    const [a, n, b, title, card] = await Promise.all([button(page), newSession(page), box(page), page.getByRole('heading', { name: 'Active Sessions' }), cards(page).first()].map(rect));
    expect(a.y).toBe(n.y);
    expect(Math.abs(a.width - n.width)).toBeLessThan(4);
    expect(b.y).toBeGreaterThan(a.y + a.height);
    expect(title.y).toBeGreaterThan(b.y + b.height);
    expect(card.y).toBeGreaterThan(title.y + title.height);
    const bar = await Promise.all(['pair', 'open', 'end'].map((x) => rect(page.locator(`[data-assistant="${x}"]`))));
    for (const x of bar) expect(Math.abs(x.y - bar[0].y)).toBeLessThan(3);
    const [join, preview, end] = await Promise.all(['.btn-join', '.btn-preview', '.btn-end'].map((x) => rect(cards(page).first().locator(x))));
    expect(preview.y).toBeGreaterThan(join.y);
    expect(Math.abs(end.y + end.height / 2 - preview.y - preview.height / 2), 'on one row').toBeLessThan(3);
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(390);
  });

  test('iPad portrait: one row on top, box at full width, sessions below', async ({ page }) => {
    await open(page, RUNNING, [820, 1180]);
    await setCards(page, 3);
    const b = await rect(box(page));
    expect(b.width).toBe(788);
    expect((await rect(newSession(page))).y).toBeLessThan(b.y);
    expect((await rect(cards(page).first())).y).toBeGreaterThan(b.y + b.height);
  });

  test('"Join Session" is one line at every width, and a gap precedes the badge', async ({ page }) => {
    await open(page, RUNNING);
    for (const w of [320, 390, 700, 820, 1024, 1100, 1180, 1300, 1440]) {
      await page.setViewportSize({ width: w, height: 700 });
      await setCards(page, 2);
      for (const i of [0, 1]) {
        const card = cards(page).nth(i);
        const c = await rect(card);
        expect((await rect(card.locator('.btn-join'))).height, `${w}px`).toBeLessThan(50);
        const end = await rect(card.locator('.btn-end'));
        expect(end.x + end.width, `${w}px: End is inside the card`).toBeLessThanOrEqual(c.x + c.width);
        if (w > 640) {
          const [t, b] = [await rect(card.locator('.session-card__info')), await rect(card.locator('.agent-badge'))];
          expect(b.x - t.x - t.width).toBeGreaterThanOrEqual(9);
        }
      }
    }
  });

  test('changing the layout keeps the chat and a half-typed message', async ({ page }) => {
    const w = await open(page, RUNNING, [1180, 750]);
    const draft = chat(page).locator('#chat-input');
    await draft.fill('half a thought');
    await page.setViewportSize({ width: 390, height: 844 });
    await page.setViewportSize({ width: 1180, height: 750 });
    await expect(draft).toHaveValue('half a thought');
    expect(w.chatLoads).toBe(1);
  });
});

test('Open session opens a new browser tab', async ({ page, context }) => {
  await context.route('**/session/stub**', (r) => r.fulfill({ contentType: 'text/html', body: 'the session' }));
  await open(page, RUNNING);
  const link = page.locator('[data-assistant="open"]');
  await expect(link).toHaveAttribute('rel', 'noopener');
  const [tab] = await Promise.all([context.waitForEvent('page'), link.click()]);
  await expect(tab.locator('body')).toHaveText('the session', EXPECT);
  await expect(box(page), 'the homepage stays').toBeVisible();
});

test.describe('Preview of the Assistant\'s app', () => {
  const preview = (page) => page.locator('#assistant-preview');
  const app = (uuid, on) => ({ uuid, ending: false, endRequested: false, previewReady: on });

  // Closed box and no session cards, unless a test says otherwise.
  async function home(page, live, size = [1440, 900], found = RUNNING) {
    await page.setViewportSize({ width: size[0], height: size[1] });
    await page.addInitScript(() => localStorage.setItem('swe-swe-homepage-assistant-collapsed', '1'));
    const w = await stub(page, found);
    w.live = live;
    await page.route('**/api/sessions/live', (r) => r.fulfill({ json: { sessions: w.live, publicHostname: '', full: false } }));
    await page.goto('/');
    await expect(button(page)).toBeVisible(EXPECT);
    return w;
  }

  for (const size of [[1440, 900], [390, 844], [320, 640]]) {
    test(`follows the app and moves nothing else, box closed or open, ${size[0]}px`, async ({ page }) => {
      const w = await home(page, [app('stub', false)], size);
      await setCards(page, 0);
      await expect(button(page)).toHaveAttribute('data-uuid', 'stub', EXPECT);
      await expect(box(page)).toBeHidden();
      await expect(preview(page)).toBeHidden();
      const before = [await rect(newSession(page)), await rect(button(page))];

      w.live = [app('stub', true)];
      await expect(preview(page), 'noticed with no session card on the page').toBeVisible(EXPECT);
      await expect(preview(page)).toHaveAttribute('href', /\/proxy\/stub\/preview\/$/);
      await expect(preview(page)).toHaveAccessibleName("Preview the Assistant's app");
      const after = [await rect(newSession(page)), await rect(button(page))];
      expect(after[0]).toEqual(before[0]);
      const p = await rect(preview(page));
      expect(p.x + p.width, 'joined to the Assistant button').toBeCloseTo(after[1].x, 0);
      expect([p.y, p.height]).toEqual([after[1].y, after[1].height]);
      expect(after[1].x + after[1].width).toBeCloseTo(before[1].x + before[1].width, 0);
      if (size[0] > 640) expect(after[1]).toEqual(before[1]);
      expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(size[0]);
      if (process.env.E2E_SHOT_DIR) await page.screenshot({ path: `${process.env.E2E_SHOT_DIR}/assistant-closed-${size[0]}.png` });

      await button(page).click();
      await state(page, 'running');
      expect(await rect(preview(page))).toEqual(p);
      if (process.env.E2E_SHOT_DIR) await page.screenshot({ path: `${process.env.E2E_SHOT_DIR}/assistant-open-${size[0]}.png` });

      w.live = [app('stub', false)];
      await expect(preview(page)).toBeHidden(EXPECT);
      expect(await rect(button(page))).toEqual(before[1]);
    });
  }

  test('another session\'s app does not show here', async ({ page }) => {
    await home(page, [app('stub', false), app('other', true)]);
    await expect(button(page)).toHaveAttribute('data-uuid', 'stub', EXPECT);
    await page.waitForResponse('**/api/sessions/live');
    await page.waitForResponse('**/api/sessions/live');
    await expect(preview(page)).toBeHidden();
  });

  test('goes when the Assistant ends, and follows the one that replaces it', async ({ page }) => {
    const w = await home(page, [app('stub', true), app('next', true)]);
    await expect(preview(page)).toBeVisible(EXPECT);
    w.found = { ...RUNNING, uuid: 'next', chatPath: '/proxy/next/agentchat/' };
    await expect(preview(page)).toHaveAttribute('href', /\/proxy\/next\/preview\/$/, EXPECT);
    await expect(preview(page)).toBeVisible();
    w.found = NONE;
    await expect(preview(page)).toBeHidden(EXPECT);
    await expect(button(page)).toBeVisible();
  });

  test('the old Assistant\'s app moves to its new session card', async ({ page }) => {
    const w = await home(page, [app('stub', true)]);
    await expect(preview(page)).toBeVisible(EXPECT);
    // The page fetches a new session list when the Assistant ends. Wait for it,
    // or it can replace the card made below.
    await page.evaluate(() => { document.querySelector('.sessions-list').dataset.old = '1'; });
    w.found = NONE;
    await expect(preview(page)).toBeHidden(EXPECT);
    await expect(page.locator('.sessions-list[data-old]')).toHaveCount(0, EXPECT);
    await setCards(page, 1);
    await page.evaluate(() => {
      document.querySelector('.sessions-list .session-card').dataset.sessionUuid = 'stub';
      document.querySelector('.sessions-list .btn-preview').hidden = true;
    });
    await expect(cards(page).locator('.btn-preview')).toBeVisible(EXPECT);
  });
});
