// A page on another port of this host, such as an app in Preview, is the same
// site to the browser and carries the login cookie. It must still not be able
// to act as the user: not in chat, not by starting a session, and not by
// posting messages to the session page.

import { test, expect } from './_helpers/reaper.js';
import { endSessions, openSessionViaPost } from './_helpers/sessions.js';

const BASE_URL = process.env.E2E_BASE_URL || `http://localhost:${process.env.PORT || 3000}`;

let testSessions = [];

test.describe('a page on another port', () => {
  test.skip(!!process.env.E2E_SINGLE_PORT, 'there is only one port');
  test.beforeEach(() => { testSessions = []; });
  test.afterEach(async ({ page }, testInfo) => {
    if (testInfo.status === 'passed' && testSessions.length > 0) await endSessions(page, testSessions);
  });

  test('cannot act as the user', async ({ page, context }) => {
    const uuid = await openSessionViaPost(page, { assistant: 'opencode', session: 'chat' });
    testSessions.push(uuid);
    await page.locator('.terminal-ui__terminal').waitFor({ timeout: 40_000 });
    await page.waitForFunction(() => window.terminalUI?._acProxyMode, null, { timeout: 120_000 });
    expect(await page.evaluate(() => window.terminalUI._acProxyMode)).toBe('port');
    const chat = await page.evaluate(() =>
      new URL(document.querySelector('.terminal-ui__agent-chat-iframe').src).origin);
    const preview = await page.evaluate(() => {
      const u = new URL(location.href);
      u.port = window.terminalUI.previewProxyPort;
      return u.origin;
    });
    expect(new Set([chat, preview, new URL(BASE_URL).origin]).size).toBe(3);

    // Whatever Preview shows has that origin, its "waiting for the app" page too.
    const app = await context.newPage();
    await app.goto(preview + '/');
    expect(new URL(app.url()).origin).toBe(preview);
    const got = await app.evaluate(async ({ chat, main }) => {
      const ws = (url) => new Promise((done) => {
        const s = new WebSocket(url.replace(/^http/, 'ws'));
        s.onopen = () => { s.close(); done('open'); };
        s.onerror = () => done('refused');
      });
      const read = (url) => fetch(url, { credentials: 'include' }).then((r) => r.status, () => 'unreadable');
      await fetch(main + '/api/session/new', {
        method: 'POST', mode: 'no-cors', credentials: 'include',
        body: new URLSearchParams({ assistant: 'shell', name: 'from-another-port' }),
      });
      return { chat: await ws(chat + '/ws'), terminal: await ws(main + '/ws/00000000-0000-4000-8000-000000000000'), read: await read(chat + '/') };
    }, { chat, main: new URL(BASE_URL).origin });
    expect(got).toEqual({ chat: 'refused', terminal: 'refused', read: 'unreadable' });
    await app.close();

    const home = await context.newPage();
    await home.goto(BASE_URL);
    expect(await home.content()).not.toContain('from-another-port');
    await home.close();

    // A frame in the session page: what it posts is not taken for the chat.
    const typed = await page.evaluate(async () => {
      const ui = window.terminalUI;
      const keys = [];
      const real = ui.sendKey;
      ui.sendKey = (k) => keys.push(k);
      const post = (win) => win.eval(
        "parent.postMessage({type:'agent-chat-permission-response',keystroke:'1'},'*');parent.postMessage({type:'agent-chat-clear'},'*')");
      const frame = document.createElement('iframe');
      document.body.appendChild(frame);
      post(frame.contentWindow);
      await new Promise((r) => setTimeout(r, 600));
      const fromOther = keys.length;
      // The same words from the chat's own window are heard.
      window.dispatchEvent(new MessageEvent('message', {
        data: { type: 'agent-chat-permission-response', keystroke: '1' },
        source: document.querySelector('.terminal-ui__agent-chat-iframe').contentWindow,
      }));
      frame.remove();
      ui.sendKey = real;
      return { fromOther, fromChat: keys };
    });
    expect(typed).toEqual({ fromOther: 0, fromChat: ['1', '\r'] });
  });
});
