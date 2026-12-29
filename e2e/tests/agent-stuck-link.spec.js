import { test, expect } from './_helpers/reaper.js';
import { endSessions, openSessionViaPost, postFromChat } from './_helpers/sessions.js';

// agent-chat's "Agent stuck?" link: swe-swe advertises terminal_link=1 on the
// chat iframe and answers agent-chat-open-terminal by revealing Agent Terminal.
let sessions = [];

async function openChat(page) {
  sessions.push(await openSessionViaPost(page, { assistant: 'opencode', session: 'chat' }));
  await page.waitForFunction(() => window.terminalUI?._agentChatAvailable === true,
    null, { timeout: 90_000 });
  // The chat iframe's load switches to Agent Chat by itself; the link lives
  // inside that iframe, so nobody can tap it any earlier.
  await expect(page.locator('.terminal-ui__agent-chat-placeholder')).toHaveClass(/\bhidden\b/, { timeout: 90_000 });
}

const ask = (page) => postFromChat(page, { type: 'agent-chat-open-terminal' });

test.describe('Agent stuck? link', () => {
  test.beforeEach(() => { sessions = []; });
  test.afterEach(async ({ page }, testInfo) => {
    if (testInfo.status === 'passed') await endSessions(page, sessions);
  });

  test('chat iframe is told a terminal can be opened', async ({ page }) => {
    await openChat(page);
    const src = await page.locator('.terminal-ui__agent-chat-iframe').getAttribute('src');
    expect(new URL(src, page.url()).searchParams.get('terminal_link')).toBe('1');
  });

  test('reveals a hidden Agent Terminal and types nothing', async ({ page }) => {
    await openChat(page);
    await page.evaluate(() => window.terminalUI.setActiveInSlot('b', 'preview', { persist: false }));
    const terminal = page.locator('.terminal-ui__pane-host[data-pane="agent-terminal"]');
    await expect(terminal).toBeHidden({ timeout: 10_000 });
    await page.evaluate(() => {
      window.__typed = [];
      const ui = window.terminalUI;
      const orig = ui.sendKey.bind(ui);
      ui.sendKey = (k) => { window.__typed.push(k); orig(k); };
    });
    await ask(page);
    await expect(terminal).toBeVisible({ timeout: 10_000 });
    expect(await page.evaluate(() => window.__typed)).toEqual([]);
  });

  test('re-adds Agent Terminal when it is in no slot', async ({ page }) => {
    await openChat(page);
    await page.evaluate(() => {
      const ui = window.terminalUI;
      ui.activeBySlot.b = { tabs: ['preview'], active: 'preview' };
      ui.applyPreset();
    });
    expect(await page.evaluate(() => window.terminalUI._slotForPane('agent-terminal'))).toBeFalsy();
    await ask(page);
    await expect(page.locator('.terminal-ui__pane-host[data-pane="agent-terminal"]'))
      .toBeVisible({ timeout: 10_000 });
  });

  test('an interrupt types Esc, the line, Enter; without a connection it says so', async ({ page }) => {
    await openChat(page);
    const chat = await (await page.locator('.terminal-ui__agent-chat-iframe').elementHandle()).contentFrame();
    await chat.evaluate(() => {
      window.__answers = [];
      window.addEventListener('message', (e) => {
        if (e.data?.type === 'agent-chat-interrupt-failed') window.__answers.push(e.data.type);
      });
    });
    const run = async (offline) => {
      await chat.evaluate(() => { window.__answers = []; });
      await page.evaluate((offline) => {
        const ui = window.terminalUI;
        window.__typed = [];
        window.__ws = ui.ws;
        ui.ws = { readyState: offline ? WebSocket.CLOSED : WebSocket.OPEN, send: (b) => window.__typed.push(new TextDecoder().decode(b)) };
      }, offline);
      await postFromChat(page, { type: 'agent-chat-interrupt', text: 'hi', report_failure: true });
      await page.waitForTimeout(1000);
      const typed = await page.evaluate(() => { window.terminalUI.ws = window.__ws; return window.__typed; });
      return { typed, answers: await chat.evaluate(() => window.__answers) };
    };
    expect(await run(false)).toEqual({ typed: ['\x1b', 'hi', '\r'], answers: [] });
    expect(await run(true)).toEqual({ typed: [], answers: ['agent-chat-interrupt-failed'] });
  });

  test('pane=agent-terminal keeps the terminal in front once the chat has loaded', async ({ page }) => {
    await openChat(page);
    const url = new URL(page.url());
    url.searchParams.set('session', 'chat');
    url.searchParams.set('pane', 'agent-terminal');
    await page.goto(url.href);
    await expect(page.locator('.terminal-ui__agent-chat-placeholder')).toHaveClass(/\bhidden\b/, { timeout: 90_000 });
    await expect(page.locator('.terminal-ui__pane-host[data-pane="agent-terminal"]')).toBeVisible();
    await expect(page.locator('.terminal-ui__mobile-nav-select')).toHaveValue('agent-terminal');
    expect(new URL(page.url()).searchParams.get('pane')).toBeNull();
  });

  test.describe('phone', () => {
    test.use({ viewport: { width: 390, height: 844 } });
    test('switches the single pane to Agent Terminal', async ({ page }) => {
      await openChat(page);
      const terminal = page.locator('.terminal-ui__pane-host[data-pane="agent-terminal"]');
      await page.evaluate(() => window.terminalUI.switchMobileNav('agent-chat'));
      await expect(terminal).toBeHidden({ timeout: 10_000 });
      await ask(page);
      await expect(terminal).toBeVisible({ timeout: 10_000 });
      await expect(page.locator('.terminal-ui__mobile-nav-select')).toHaveValue('agent-terminal');
    });
  });
});
