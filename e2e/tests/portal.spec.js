// Team portal across three containers: scripts/e2e-portal.sh starts them and
// makes sure the owner's and the guest's cannot reach each other.

import { test, expect as slowExpect } from '@playwright/test';
import { execFileSync } from 'node:child_process';
import net from 'node:net';
import { login, openSessionViaPost, endSessions, BASE_URL } from './_helpers/sessions.js';

const NAME = process.env.E2E_PORTAL;
const OWNER = process.env.E2E_PORTAL_OWNER_URL;
const GUEST = process.env.E2E_PORTAL_GUEST_URL;
const expect = slowExpect.configure({ timeout: 30_000 }); // no model to wait for
const HUB = new URL(process.env.E2E_PORTAL_ADDRESS || 'http://hub').host;
const docker = (...args) => execFileSync('docker', args, { encoding: 'utf8' });

test.skip(!NAME, 'needs the three containers of scripts/e2e-portal.sh');
test.describe.configure({ mode: 'serial', retries: 0 });

let hub, owner, guest; // one page each, all logged in
let id; // the shared session

const post = async (page, path, data = {}) => {
  const r = await page.request.post(path, { data });
  if (!r.ok()) throw new Error(`${path}: ${r.status()} ${await r.text()}`);
  return r.json();
};
const share = (shared) => post(owner, `/api/portal/share?session=${id}`, { shared });
const card = () => guest.locator(`[data-team-session-uuid="${id}"]`);
const notice = () => guest.locator('.terminal-ui__team-notice');
const gone = () => guest.locator('.session-gone');

async function openAsGuest() {
  await guest.goto('/');
  await card().locator('a.btn-join').click();
  await expect(guest.locator('.terminal-ui__team-box')).toHaveText("On Owner's laptop");
}

// Where the panes have their own addresses: blocked, a page has only one.
const PANE_PORTS = /^https?:\/\/[^/]+:(2[0-9]|3[0-9])\d{3}\//;

const show = (page, name) => page.evaluate((p) => {
  const ui = window.terminalUI;
  const slot = ui._slotForPane(p);
  if (slot) ui.setActiveInSlot(slot, p, { persist: false });
  else ui.autoAddPaneToHome(p, { activate: true });
}, name);

const terminalText = (page) => page.evaluate(() => {
  const b = window.terminalUI.term.buffer.active;
  let out = '';
  for (let i = 0; i < b.length; i++) out += b.getLine(i).translateToString(true);
  return out;
});

async function type(page, text) {
  const bare = (s) => s.replace(/\s/g, '');
  await expect(async () => {
    await show(page, 'agent-terminal'); // another tab may come to the front
    await page.locator('.terminal-ui__terminal .xterm-screen').first().click({ timeout: 2000 });
    await page.keyboard.press('Control+u');
    await page.keyboard.type(text);
    // It may also do so while we type, and get the rest.
    await expect.poll(async () => bare(await terminalText(page)).endsWith(bare(text)), { timeout: 5000 }).toBe(true);
    expect(await page.evaluate(() => document.activeElement.className)).toContain('xterm-helper-textarea');
  }).toPass();
  await page.keyboard.press('Enter');
}

// The owner types a sum; the guest's terminal shows the answer too.
let sums = 0;
async function watchingWorks(timeout = 20_000) {
  const n = 1000 + ++sums;
  await type(owner, `echo sum-$((${n}*3))-`);
  for (const page of [guest, owner]) {
    await expect.poll(() => terminalText(page), { timeout }).toContain(`sum-${n * 3}-`);
  }
}

// Browsers encrypt saved secrets, and md-serve offers its editor, only on https
// or localhost, so this puts the guest's box on localhost.
async function guestOnLocalhost(browser, use) {
  const { hostname, port } = new URL(GUEST);
  const servers = [];
  const forward = async (to, here) => {
    const server = net.createServer((from) => {
      const conn = net.connect(to, hostname);
      for (const [a, b] of [[from, conn], [conn, from]]) a.on('error', () => b.destroy()).pipe(b);
    });
    servers.push(server);
    await new Promise((resolve, reject) => server.on('error', reject).listen(here, '127.0.0.1', resolve));
    return server.address().port;
  };
  const main = await forward(port, 0);
  // A teammate's panes are only shown on their own ports; scripts/e2e-portal.sh has the list.
  for (const first of [23500, 24500, 27500, 29500]) {
    for (let p = first; p < first + 5; p++) await forward(p, p);
  }
  const context = await browser.newContext({ baseURL: `http://localhost:${main}`, storageState: { cookies: [], origins: [] } });
  try {
    await use(await context.newPage());
  } finally {
    await context.close();
    for (const server of servers) server.close();
  }
}

async function pane(page, name) {
  const frame = page.locator(`iframe[data-pane="${name}"]`);
  await expect(async () => {
    await show(page, name); // again: Preview comes to the front when its app starts
    await expect(frame).toHaveAttribute('src', /./, { timeout: 2000 });
    await page.waitForTimeout(1000);
    await expect(frame).toBeVisible({ timeout: 1000 });
  }).toPass({ timeout: 90_000 });
  return frame;
}

test.beforeAll(async ({ browser }) => {
  const open = async (baseURL) => {
    // Three boxes on one hostname would share cookies, hence three contexts.
    const context = await browser.newContext({ baseURL, storageState: { cookies: [], origins: [] } });
    const page = await context.newPage();
    page.on('dialog', (d) => d.accept());
    await login(page);
    return page;
  };
  [hub, owner, guest] = [await open(BASE_URL), await open(OWNER), await open(GUEST)];
  docker('exec', `${NAME}-owner`, 'sh', '-c', 'cd /workspace && echo from-the-owner > e2e-notes.txt && echo "<h1>Owner app</h1>" > index.html');
});

test.afterAll(async () => {
  for (const page of [hub, owner, guest]) await page?.context().close();
});

test('the machine name starts from the login name', async () => {
  await owner.goto('/#settings/team');
  const name = owner.locator('#portal-name');
  await expect(owner.locator('#portal-name-hint')).toContainText('your team sees "owner"'); // its hostname
  for (const [stored, shown] of [['Ann', "Ann's machine"], ['User1234', '']]) {
    await owner.evaluate((n) => localStorage.setItem('swe-swe-username', n), stored);
    await owner.reload();
    await expect(name).toHaveValue(shown);
  }
  // Without a name, joining asks for one before it tries the link.
  await owner.goto('/#settings/team');
  const status = owner.locator('#portal-status');
  await owner.locator('#portal-join-link').fill('not a link');
  await owner.locator('#portal-join').click();
  await expect(status).toHaveText('Type your name first.');
  await owner.locator('#portal-your-name').fill('Ann');
  await expect(name).toHaveValue("Ann's machine");
  await owner.locator('#portal-join').click();
  await expect(status).toContainText('Not done');
  await expect(owner.locator('#portal-you-name')).toHaveText('Your team sees you as Ann');
  await owner.evaluate(() => localStorage.removeItem('swe-swe-username'));
});

test('host, join and share', async () => {
  const { join_link: link } = await post(hub, '/api/portal/host', { address: process.env.E2E_PORTAL_ADDRESS, name: 'Hub' });
  for (const [page, name] of [[owner, "Owner's laptop"], [guest, "Guest's laptop"]]) {
    await post(page, '/api/portal/join', { link, name });
    await expect.poll(() => page.request.get('/api/portal').then((r) => r.json()).then((s) => s.status)).toBe('connected');
  }
  id = await openSessionViaPost(owner, { assistant: 'shell', session: 'chat', name: 'portal-e2e' });
  await owner.locator('.terminal-ui__terminal').waitFor();
  await guest.goto('/');
  await expect(guest.locator('#team-sessions-list')).toContainText(`Nobody else on ${HUB} is sharing`);
  await share(true);
  await expect(card()).toContainText("On Owner's laptop", { timeout: 15_000 });

  // Share session, in the session's own Settings.
  await owner.locator('settings-gear button').first().click();
  await owner.locator('.settings-panel__nav-item[data-tab="share"]').click();
  const pane = owner.locator('.settings-panel__pane[data-pane="share"]');
  await expect(pane.locator('#settings-portal-share')).toContainText(`Shared on ${HUB}`);
  await expect(pane.locator('#settings-portal-share-box')).toBeChecked();
  await expect(pane.locator('#settings-portal-none')).toBeHidden();
  await owner.screenshot({ path: test.info().outputPath('share-with-portal.png') });
  await owner.keyboard.press('Escape');
});

test('renaming a machine keeps everyone connected', async () => {
  const since = async () => (await (await owner.request.get('/api/portal')).json()).boxes[0].since;
  const before = await since();
  await owner.goto('/#settings/team');
  const name = owner.locator('#portal-name');
  await expect(name).toHaveValue("Owner's laptop");
  for (const next of ['Renamed box', "Owner's laptop"]) {
    await name.fill(next);
    await owner.locator('#portal-rename').click();
    await expect(owner.locator('#portal-status')).toHaveText('Name saved.');
    await expect(card()).toContainText('On ' + next, { timeout: 15_000 });
  }
  expect(await since()).toBe(before);
  await owner.goBack();
  await owner.locator('.terminal-ui__terminal').waitFor();
});

test('saving a login does not take over the author the owner\'s repo sets', async () => {
  docker('exec', `${NAME}-owner`, 'git', '-C', '/workspace', 'config', 'user.name', 'Repo Owner');
  docker('exec', `${NAME}-owner`, 'git', '-C', '/workspace', 'config', 'user.email', 'repo-owner@example.com');
  await owner.evaluate(() => localStorage.setItem('swe-swe-creds:git.example.com',
    JSON.stringify({ username: 'ann-login', token: 'old-token', name: 'Ann', email: 'ann@example.com' })));
  await owner.reload();
  await owner.locator('.terminal-ui__terminal').waitFor();
  await owner.locator('settings-gear button').first().click();
  await owner.locator('.settings-panel__nav-item[data-tab="git"]').click();
  await expect(owner.locator('#settings-cred-host')).toHaveValue('git.example.com');
  await expect(owner.locator('#settings-cred-email')).toHaveValue('repo-owner@example.com');
  await owner.locator('#settings-cred-token').fill('new-token');
  await owner.locator('#settings-cred-save').click();
  await expect(owner.locator('#settings-cred-status')).toContainText('Stored on server for: git.example.com');
  expect(await owner.evaluate(() => JSON.parse(window.sweSecrets.getItem('swe-swe-creds:git.example.com'))))
    .toEqual({ username: 'ann-login', token: 'new-token', name: 'Ann', email: 'ann@example.com' });
  await owner.locator('.settings-panel__footer-close').click();
});

test('a teammate\'s session does not get the secrets saved here', async ({ browser }) => {
  await guestOnLocalhost(browser, async (page) => {
    let sent = [];
    page.on('websocket', (ws) => ws.on('framesent', (f) => sent.push(String(f.payload))));
    page.on('request', (r) => sent.push(r.url() + ' ' + (r.postData() || '')));
    const sentText = () => sent.join('\n');
    const reason = () => page.evaluate(() => window.terminalUI?._autoRestoreReason);
    // The repo is trusted, so only "it is a teammate's" can hold them back.
    const save = async () => {
      await page.evaluate(() => {
        const repo = window.location.origin + '|' + document.querySelector('terminal-ui').dataset.initSha;
        localStorage.setItem('swe-swe-creds:git.example.com', JSON.stringify({ username: 'ann', token: 'FAKE-TOKEN' }));
        localStorage.setItem('swe-swe:signing-key:SHA256:fake', JSON.stringify({ pem: 'FAKE-PEM', label: 'fake' }));
        localStorage.setItem('swe-swe-env:' + repo, 'E2E_FAKE=FAKE-ENV');
        localStorage.setItem('swe-swe:signing-trust:' + repo, JSON.stringify({ fingerprint: 'SHA256:fake', savedAt: Date.now() }));
      });
      sent = [];
      await page.reload();
      await expect.poll(reason).toBeTruthy();
      expect(await page.evaluate(() => [window.sweSecrets.protection, window.sweSecrets.getItem('swe-swe-creds:git.example.com')]))
        .toEqual(['encrypted', expect.stringContaining('FAKE-TOKEN')]);
      expect(await page.evaluate(() => JSON.stringify(localStorage))).not.toMatch(/FAKE-/);
    };
    await login(page);

    // Our own session gets them: this test can see them being sent.
    const own = await openSessionViaPost(page, { assistant: 'shell', session: 'terminal' });
    await expect.poll(reason).toBeTruthy();
    await save();
    expect(await reason()).toBe('ok');
    for (const secret of ['FAKE-TOKEN', 'FAKE-PEM', 'FAKE-ENV']) await expect.poll(sentText).toContain(secret);
    await endSessions(page, [own]);

    await page.goto('/');
    await page.locator(`[data-team-session-uuid="${id}"] a.btn-join`).click();
    await expect(page.locator('.terminal-ui__team-box')).toHaveText("On Owner's laptop");
    await expect.poll(reason).toBeTruthy();
    await save();
    expect(await reason()).toBe('joined');
    await page.waitForTimeout(2000);
    expect(sent.length).toBeGreaterThan(0);
    expect(sentText()).not.toMatch(/FAKE-/);
  });
});

test('a guest watches the terminals and cannot use them', async () => {
  await openAsGuest();
  await watchingWorks();
  // The terminal keeps the size it has at the owner's, whatever the guest's.
  const size = (page) => page.evaluate(() => [window.terminalUI.term.cols, window.terminalUI.term.rows].join('x'));
  await guest.setViewportSize({ width: 700, height: 500 });
  await guest.waitForTimeout(1000);
  await expect.poll(() => size(guest)).toBe(await size(owner));
  await expect(guest.locator('.terminal-ui__slot-tab[data-pane="agent-terminal"]')).toHaveText(/Agent Terminal \(watch only\)/);
  await guest.setViewportSize({ width: 1280, height: 720 });

  // Typing on the page, and past the page: the owner's machine drops both.
  await show(guest, 'agent-terminal');
  await guest.locator('.terminal-ui__terminal .xterm-screen').first().click();
  await guest.keyboard.type('echo guest-typed');
  await guest.keyboard.press('Enter');
  await guest.evaluate(() => {
    const ws = window.terminalUI.ws;
    ws.send(new TextEncoder().encode('echo guest-forced\r'));
    ws.send(new Uint8Array([0, 0, 10, 0, 20]));
    ws.send(JSON.stringify({ type: 'rename_session', name: 'taken-over' }));
    ws.send(JSON.stringify({ type: 'set_env', env: 'A=1' }));
  });
  await watchingWorks();
  for (const page of [guest, owner]) expect(await terminalText(page)).not.toContain('guest-');
  await expect(owner.locator('.terminal-ui__session-name')).toHaveText('portal-e2e');

  // The Terminal is there once the owner opens it.
  const shell = async (page) => (await pane(page, 'shell')).contentFrame();
  const shellText = async (page) => (await (await shell(page)).locator('.xterm-rows').first().innerText()).replace(/\s+/g, ' ');
  await expect.poll(() => shellText(guest)).toContain("not open on Owner's laptop yet");
  await guest.screenshot({ path: test.info().outputPath('terminal-not-open.png') });
  await (await shell(owner)).locator('.xterm-screen').first().click();
  await owner.keyboard.type('echo in-$((6*7))-terminal');
  await owner.keyboard.press('Enter');
  await expect.poll(() => shellText(guest), { timeout: 60_000 }).toContain('in-42-terminal');
  await show(guest, 'agent-terminal');
  await show(owner, 'agent-terminal');

  // Settings: a name, the looks, and Leave.
  await guest.locator('settings-gear button').first().click();
  const panel = guest.locator('.settings-panel');
  await expect(panel.locator('.settings-panel__nav-item:visible')).toHaveText([/Session/, /Appearance/]);
  await expect(panel.locator('#settings-leave-session')).toBeVisible();
  await expect(panel.locator('#settings-end-session')).toBeHidden();
  await expect(panel.locator('#settings-session-save')).toBeHidden();
  await guest.screenshot({ path: test.info().outputPath('guest-settings.png') });
  await panel.locator('.settings-panel__footer-close').click();

  // Addresses that are not a guest's.
  const status = async (method, path) => (await guest.request.fetch(path, { method, data: method === 'GET' ? undefined : '{}' })).status();
  for (const [method, path] of [
    ['POST', `/api/session/${id}/end`], ['GET', `/api/session/${id}/chatlog`],
    ['POST', `/proxy/${id}/agentchat/mcp`], ['POST', `/proxy/${id}/agentchat/api/secret`],
    ['POST', `/proxy/${id}/files/e2e-notes.txt`], ['PUT', `/proxy/${id}/files/e2e-notes.txt?edit=1`],
    ['POST', `/api/session/${id}/guest-edits/1/undo`],
    ['POST', `/proxy/${id}/preview/__agent-reverse-proxy-debug__/vhost-pin`],
  ]) expect(await status(method, path), `${method} ${path}`).toBe(404);
  // No agent has started the chat yet, so nobody would see an edit.
  expect(await status('POST', `/proxy/${id}/files/e2e-notes.txt?edit=1`)).toBe(503);
  expect(docker('exec', `${NAME}-owner`, 'cat', '/workspace/e2e-notes.txt')).toBe('from-the-owner\n');
});

test('people chat, and the agent hears only the user', async () => {
  await watchingWorks();
  await expect(notice()).toBeHidden(); // same version everywhere
  // Of the saved git logins only a guest's email leaves, for when the user quotes them.
  await guest.evaluate(() => localStorage.setItem('swe-swe-creds:git.example.com',
    JSON.stringify({ username: 'ann-login', token: 'ann-token', email: ' ann@example.com ' })));
  await owner.evaluate(() => localStorage.setItem('swe-swe-creds:git.example.com',
    JSON.stringify({ username: 'ben-login', token: 'ben-token', email: 'ben@example.com' })));
  for (const page of [owner, guest]) {
    await page.reload(); // saved logins are read when the page opens
    await page.locator('.terminal-ui__terminal').waitFor();
  }
  await watchingWorks();

  // An agent starts its chat server itself; here the shell stands in for it.
  const local = process.env.E2E_AGENT_CHAT_BIN;
  // What is added to /tmp/agent-in reaches it as if from the agent.
  await type(owner, `: > /tmp/agent-in; (tail -f /tmp/agent-in | ${local ? '/tmp/agent-chat' : 'swe-npx -y @choonkeat/agent-chat'} >/tmp/agent-out 2>/dev/null) &`);
  const [guestChat, ownerChat] = [guest, owner].map((p) => p.frameLocator('.terminal-ui__agent-chat-iframe'));
  await expect(guestChat.locator('#chat-input')).toBeVisible({ timeout: 90_000 });
  if (!local) return; // the published agent-chat may not know guests yet
  await expect(guestChat.locator('#guest-note')).toBeVisible();
  await expect(ownerChat.locator('#guest-note')).toBeHidden();
  const before = await terminalText(owner);
  await guestChat.locator('#chat-input').fill('hello from the guest');
  await guestChat.locator('#chat-input').press('Enter');
  await expect(ownerChat.getByText('hello from the guest').first()).toBeVisible();
  // It wakes nobody: that would be typed in the terminal, a shell here.
  await owner.waitForTimeout(5000);
  expect(await terminalText(owner)).toBe(before);

  const bubble = (chat, text) => chat.locator('.bubble.user', { hasText: text });
  const box = (chat) => chat.locator('#chat-input');
  const says = async (chat, text) => {
    await box(chat).fill(text);
    await box(chat).press('Enter');
    for (const c of [guestChat, ownerChat]) await expect(bubble(c, text)).toBeVisible();
  };
  // Who wrote it, as each side sees it: a name on the left, or one's own.
  const from = async (text, writer, name) => {
    for (const c of [guestChat, ownerChat]) {
      if (c === writer) await expect(bubble(c, text)).not.toHaveClass(/mate/);
      else await expect(bubble(c, text)).toHaveClass(/mate/);
      await expect(bubble(c, text).locator('.from-name')).toHaveText(c === writer ? [] : [name]);
    }
  };

  // Both still have the name their browser was given, and are asked for one.
  const ask = (page) => page.locator('.terminal-ui__name-notice');
  await expect(ask(owner)).toContainText(/Teammates see you as User\d+\./);
  await expect(ask(guest)).toBeVisible();
  await from('hello from the guest', guestChat, await guest.evaluate(() => localStorage.getItem('swe-swe-username')));

  const profile = async (page, name, pick) => {
    // It opens the homepage's Settings beside the session, which follows.
    const [home] = await Promise.all([
      page.context().waitForEvent('page'),
      ask(page).getByRole('button', { name: 'Set your name' }).click(),
    ]);
    await home.locator('#settings-username').fill(name);
    await pick(home);
    await home.locator('#settings-profile-save').click();
    await expect(home.locator('#settings-profile-status')).toHaveText('Saved.');
    await home.screenshot({ path: test.info().outputPath(`profile-${name}.png`) });
    await home.close();
    await page.bringToFront();
    await expect(ask(page)).toBeHidden();
  };
  await profile(owner, 'Ben', async (page) => {
    await page.locator('#settings-icon-kind [data-kind="emoji"]').click();
    await page.locator('#settings-icon-choices button').nth(1).click();
  });
  const given = await guest.evaluate(() => localStorage.getItem('swe-swe-username'));
  await profile(guest, 'Ann', async (page) => {
    await page.locator('#settings-icon-kind [data-kind="photo"]').click();
    await page.locator('#settings-icon-file').setInputFiles('../cmd/swe-swe/templates/host/swe-swe-server/static/icon-512.png');
    await expect(page.locator('#settings-icon-preview img')).toHaveAttribute('src', /^data:image\/jpeg/);
  });

  // The guest has written already; the owner had not.
  for (const c of [guestChat, ownerChat]) await expect(c.locator('.renamed', { hasText: 'is now' })).toHaveText([`${given} is now Ann`]);

  await box(guestChat).pressSequentially('typed by');
  await expect(ownerChat.locator('#typing-line')).toHaveText('Ann is typing');
  await expect(guestChat.locator('#typing-line')).toHaveText('');
  await says(guestChat, 'typed by the guest');
  await expect(ownerChat.locator('#typing-line')).toHaveText('');
  await says(ownerChat, 'typed by the owner');
  const check = async () => {
    await from('typed by the guest', guestChat, 'Ann');
    await from('typed by the owner', ownerChat, 'Ben');
    await expect(bubble(ownerChat, 'typed by the guest').locator('.avatar img')).toHaveAttribute('src', /^data:image\/jpeg/);
    await expect(bubble(guestChat, 'typed by the owner').locator('.avatar')).toHaveText('\u{1F419}');
  };
  await check();
  for (const [page, who] of [[owner, 'owner'], [guest, 'guest']]) {
    await page.screenshot({ path: test.info().outputPath(`chat-${who}.png`) });
  }
  // Each page tells the idle agent about its messages in the terminal: the
  // words, then Enter. A reload between the two would leave the words there.
  let last;
  await expect(async () => {
    const now = await terminalText(owner);
    const same = now === last;
    last = now;
    expect(same && /\$\s*$/.test(now)).toBe(true);
  }).toPass({ intervals: [5000] });
  for (const page of [owner, guest]) await page.reload();
  await check();

  // The user passes on what the guest said.
  const draft = async (text) => {
    await bubble(ownerChat, text).locator('.bubble-menu-btn, .bubble-pending-menu').click();
    await ownerChat.locator('[data-action="draft-reply"]').click();
    await expect(box(ownerChat)).toHaveValue(`> ${text}\n\n`);
  };
  await draft('typed by the guest');
  await box(ownerChat).press('End');
  await box(ownerChat).pressSequentially('passed on');
  await box(ownerChat).press('Enter');
  await expect(bubble(guestChat, 'passed on')).toBeVisible();

  // The agent reads the user's messages, and of the guest's what was quoted.
  const asAgent = (msg) => execFileSync('docker', ['exec', '-i', `${NAME}-owner`, 'sh', '-c', 'cat >> /tmp/agent-in'],
    { input: JSON.stringify({ jsonrpc: '2.0', ...msg }) + '\n' });
  asAgent({ id: 1, method: 'initialize', params: { protocolVersion: '2025-06-18', capabilities: {}, clientInfo: { name: 'e2e', version: '0' } } });
  asAgent({ method: 'notifications/initialized' });
  asAgent({ id: 2, method: 'tools/call', params: { name: 'check_messages', arguments: {} } });
  let answer;
  await expect.poll(() => {
    answer = docker('exec', `${NAME}-owner`, 'cat', '/tmp/agent-out').split('\n').filter(Boolean).map((l) => JSON.parse(l)).find((m) => m.id === 2);
    return !!answer;
  }).toBe(true);
  const heard = answer.result.content.map((c) => c.text).join('\n');
  expect(heard).toContain('typed by the owner');
  expect(heard).toContain('> typed by the guest\n\npassed on');
  expect(heard).toContain('(Quotes Ann <ann@example.com>, a guest)');
  expect(heard).not.toMatch(/hello from|ben@example|-login|-token/);
  for (const c of [guestChat, ownerChat]) expect(await c.locator('html').innerHTML()).not.toContain('ann@example.com');
});

test('Preview and Files show the owner\'s', async () => {
  await type(owner, 'python3 -m http.server $PORT >/dev/null 2>&1 &');
  const preview = await pane(guest, 'preview');
  await expect(async () => {
    const frames = guest.frames().filter((f) => f !== guest.mainFrame());
    const texts = await Promise.all(frames.map((f) => f.evaluate(() => document.body?.innerText || '').catch(() => '')));
    expect(texts.join('\n')).toContain('Owner app');
  }).toPass({ timeout: 60_000 });
  // The guest's own published port, not the path form.
  expect(await preview.getAttribute('src')).toMatch(/:235\d\d\//);

  await expect(async () => {
    const files = await pane(guest, 'files'); // again: Preview can still come to the front
    await expect(files.contentFrame().getByText('e2e-notes.txt').first()).toBeVisible({ timeout: 5000 });
  }).toPass({ timeout: 60_000 });
  // Opened before the page has heard of that port, as the front tab is.
  for (let i = 0; i < 3; i++) {
    await openAsGuest();
    await show(guest, 'files');
    await expect(guest.locator('iframe[data-pane="files"]')).toHaveAttribute('src', /:295\d\d\//);
  }
});

test('with one address, a teammate\'s panes wait for the user\'s OK', async () => {
  const leave = async () => expect((await guest.request.post(`/api/session/${id}/leave`)).ok()).toBe(true);
  const texts = async () => (await Promise.all(guest.frames().filter((f) => f !== guest.mainFrame())
    .map((f) => f.evaluate(() => document.body?.innerText || '').catch(() => '')))).join('\n');
  await leave(); // opened anew: the panes' addresses were reached before
  await guest.route(PANE_PORTS, (route) => route.abort());
  await openAsGuest();
  await watchingWorks();
  const frame = (name) => guest.locator(name === 'agent-chat' ? '.terminal-ui__agent-chat-iframe' : `.terminal-ui__iframe[data-pane="${name}"]`).contentFrame();
  const proceed = { name: 'Proceed anyway (dangerous)' };
  for (const name of ['agent-chat', 'files', 'preview']) {
    if (name === 'agent-chat' && !await guest.locator('.terminal-ui__slot-tab[data-pane="agent-chat"]').count()) continue;
    await show(guest, name);
    await expect(frame(name).getByRole('heading', { name: /^Page from .* not shown$/ })).toBeVisible({ timeout: 60_000 });
    await expect(frame(name).getByRole('button', proceed)).toBeVisible();
  }
  await guest.screenshot({ path: test.info().outputPath('one-address.png') });
  // Asked for in any other way, it is still not a page.
  const answer = await guest.request.get(`/proxy/${id}/preview/`, { headers: { Accept: '*/*' } });
  expect(answer.headers()['content-type']).toBe('text/plain; charset=utf-8');
  expect(answer.headers()['content-security-policy']).toMatch(/^sandbox;/);

  // One click shows all of the session's panes.
  await frame('preview').getByRole('button', proceed).click();
  await expect.poll(texts, { timeout: 60_000 }).toContain('Owner app');
  await show(guest, 'files');
  await expect(frame('files').getByText('e2e-notes.txt').first()).toBeVisible({ timeout: 60_000 });
  await guest.screenshot({ path: test.info().outputPath('proceeded.png') });

  // Leaving ends it. With the panes' addresses in reach there is no such button.
  await leave();
  await guest.unroute(PANE_PORTS);
  await openAsGuest();
  await expect(async () => {
    const page = await (await guest.request.get(`/proxy/${id}/preview/`, { headers: { Accept: 'text/html' } })).text();
    expect(page).toContain('not shown');
    expect(page).not.toContain('Proceed anyway');
  }).toPass({ timeout: 60_000 });
});

test('a guest edits a file, the chat says so, and the user undoes it', async ({ browser }) => {
  test.skip(!process.env.E2E_AGENT_CHAT_BIN, 'the published agent-chat may not know guests yet');
  const file = (text) => expect.poll(() => docker('exec', `${NAME}-owner`, 'cat', '/workspace/e2e-notes.txt')).toBe(text);
  const chat = owner.frameLocator('.terminal-ui__agent-chat-iframe');
  const line = chat.locator('.guest-edit');
  await guest.goto('/'); // with one person of that machine in the chat, the line has their name
  await guestOnLocalhost(browser, async (page) => {
    await login(page);
    await page.evaluate(() => localStorage.setItem('swe-swe-username', 'Cat'));
    await page.goto('/');
    await page.locator(`[data-team-session-uuid="${id}"] a.btn-join`).click();
    const files = (await pane(page, 'files')).contentFrame();
    await files.getByText('e2e-notes.txt').first().click();
    const open = async () => {
      await files.getByRole('button', { name: 'Edit' }).click();
      return files.frameLocator('.md-serve-edit-frame');
    };
    const save = async (editor, text) => {
      await editor.locator('#text').fill(text);
      await editor.locator('#save').click();
      await expect(editor.locator('#save')).toHaveText(/Saved/);
    };
    const editor = await open();
    await save(editor, 'from-the-guest\n');
    await file('from-the-guest\n');
    await expect(line.locator('summary')).toHaveText(/^Edited e2e-notes\.txt, \+1 -1$/);
    // A second save adds to the same line.
    await save(editor, 'from-the-guest\nand more\n');
    await expect(line.locator('summary')).toHaveText(/^Edited e2e-notes\.txt, \+2 -1$/);
    await expect(line).toHaveCount(1);
    await expect(line.locator('.from-name')).toHaveText('Cat');
    await show(owner, 'agent-chat');
    await line.locator('summary').click();
    await expect(line.locator('.removed')).toHaveText('-from-the-owner');
    await owner.screenshot({ path: test.info().outputPath('edit-owner.png') });
    // Guests see the line, without Undo.
    const theirs = page.frameLocator('.terminal-ui__agent-chat-iframe').locator('.guest-edit');
    await expect(theirs).toHaveCount(1);
    await expect(theirs.locator('button')).toHaveCount(0);
    await page.screenshot({ path: test.info().outputPath('edit-guest.png') });

    // Changed since: Undo says so and leaves the file alone.
    docker('exec', `${NAME}-owner`, 'sh', '-c', 'echo by-the-agent > /workspace/e2e-notes.txt');
    await line.getByRole('button', { name: 'Undo' }).click();
    await expect(chat.getByText('This file has changed since')).toBeVisible();
    await owner.screenshot({ path: test.info().outputPath('undo-refused.png') });
    await file('by-the-agent\n');

    docker('exec', `${NAME}-owner`, 'sh', '-c', "printf 'from-the-guest\\nand more\\n' > /workspace/e2e-notes.txt");
    await line.getByRole('button', { name: 'Undo' }).click();
    await expect(line.locator('summary')).toHaveText(/^Edited e2e-notes\.txt, undone$/);
    await expect(line.getByRole('button', { name: 'Undo' })).toHaveCount(0);
    await file('from-the-owner\n');
  });
  await openAsGuest();
});

test('the homepage: one wording, Preview, and a machine with no room', async () => {
  test.setTimeout(240_000);
  const shot = (page, name) => page.screenshot({ path: test.info().outputPath(name), fullPage: true });
  const back = owner.url();
  // The shell of the other tests has no card on its own homepage; an agent does.
  const agent = await openSessionViaPost(owner, { assistant: 'opencode', name: 'with-a-card' });
  await owner.locator('.terminal-ui__terminal').waitFor();
  // It exists once its page has connected.
  await expect(() => post(owner, `/api/portal/share?session=${agent}`, { shared: true })).toPass();
  const ownCard = owner.locator(`[data-session-uuid="${agent}"]`);
  const agentCard = guest.locator(`[data-team-session-uuid="${agent}"]`);
  const label = ownCard.locator('.shared-line__text');
  await owner.goto('/');
  await expect(label).toHaveText(`Shared on ${HUB}`);
  await shot(owner, 'own-card.png');
  await guest.goto('/');
  await expect(guest.locator('#team-sessions-title')).toHaveText(`Shared on ${HUB}`);
  await expect(agentCard).toBeVisible();
  await shot(guest, 'team.png');
  await ownCard.getByRole('link', { name: 'Change sharing' }).click();
  const box = owner.locator('#settings-portal-share-box');
  await expect(box).toBeChecked();
  const header = owner.locator('.terminal-ui__shared');
  await expect(header).toHaveText(`Shared on ${HUB}`);
  expect(new URL(owner.url()).hash).toBe(''); // a reload does not open it again
  await shot(owner, 'change.png');
  await box.uncheck();
  await expect(owner.locator('#settings-portal-share-status')).toHaveText('Not shared any more.');
  await expect(header).toBeHidden();
  // Shared from somewhere else: the page finds out by itself.
  await owner.reload();
  await post(owner, `/api/portal/share?session=${agent}`, { shared: true });
  await expect(header).toBeVisible({ timeout: 15_000 });
  await shot(owner, 'header.png');
  await header.click();
  await expect(box).toBeChecked();
  await box.uncheck();
  await expect(header).toBeHidden();
  // The guest is told whose machine it is instead.
  await expect(guest.locator('.terminal-ui__shared:visible')).toHaveCount(0);
  await owner.goto('/');
  await expect(ownCard).toBeVisible();
  await expect(label).toHaveCount(0);
  await expect(agentCard).toHaveCount(0);
  await owner.request.post(`/api/session/${agent}/end`);

  // Preview opens a session that is not open here.
  await guest.request.post(`/api/session/${id}/leave`);
  const join = card().locator('.btn-join');
  const preview = card().locator('.btn-preview');
  await expect(preview).toBeEnabled();
  await expect(card().getByRole('button', { name: 'Leave' })).toHaveCount(0);
  const [tab] = await Promise.all([guest.waitForEvent('popup'), preview.click()]);
  await expect(tab.getByText('Owner app')).toBeVisible();
  await tab.close();

  // The guest's machine has 5 places, and one is taken now.
  const own = [];
  const add = async () => {
    own.push(await openSessionViaPost(guest, { assistant: 'shell', name: `own-${own.length}` }));
    await guest.locator('.terminal-ui__terminal').waitFor();
    await expect.poll(async () => (await (await guest.request.get('/api/sessions/live')).json()).sessions.length).toBe(own.length);
  };
  for (let i = 0; i < 4; i++) await add();
  await guest.goto('/');
  const newSession = guest.locator('#btn-new-session');
  await expect(newSession).toBeDisabled();
  await expect(guest.locator('#no-room')).toBeVisible();
  await expect(join).toHaveAttribute('href', /session/); // it has its place
  await shot(guest, 'full-joined.png');
  await card().getByRole('button', { name: 'Leave' }).click();
  await expect(newSession).toBeEnabled();
  await expect(guest.locator('#no-room')).toBeHidden();

  await add();
  await guest.goto('/');
  await expect(join).toBeDisabled();
  await expect(preview).toBeDisabled();
  await expect(card()).toContainText('No room for another session');
  await shot(guest, 'full-not-joined.png');
  const size = guest.viewportSize();
  await guest.setViewportSize({ width: 390, height: 844 });
  await shot(guest, 'full-phone.png');
  await guest.setViewportSize(size);
  for (const x of own) await guest.request.post(`/api/session/${x}/end`);
  await expect(join).toBeEnabled({ timeout: 60_000 });
  await expect(newSession).toBeEnabled();
  await shot(guest, 'room-again.png');

  await owner.goto(back);
  await owner.locator('.terminal-ui__terminal').waitFor();
  await openAsGuest();
});

test('Agent View shows the owner\'s browser', async () => {
  test.setTimeout(300_000);
  await type(owner, 'curl -s -X POST "http://localhost:$SWE_SERVER_PORT/api/session/$SESSION_UUID/browser/start?key=$MCP_AUTH_KEY"; echo');
  await guest.waitForFunction(() => window.terminalUI.browserStarted === true, null, { timeout: 120_000 });
  const view = await pane(guest, 'browser');
  const seen = view.contentFrame();
  await expect(seen.locator('canvas').first()).toBeVisible({ timeout: 120_000 });
  await expect(seen.locator('#statusText')).toContainText('Connected');
  await expect(seen.locator('#modeToggle')).toHaveText('Watch only');
  // A guest's page that sends clicks and keys all the same: the pointer on the
  // owner's screen stays, while an owner's moves it.
  const pointer = () => docker('exec', `${NAME}-owner`, 'sh', '-c', 'for d in /tmp/.X11-unix/X*; do DISPLAY=:${d##*X} python3 /tmp/pointer.py; done').trim();
  docker('exec', `${NAME}-owner`, 'sh', '-c', `cat > /tmp/pointer.py <<'EOF'
import ctypes, os
x = ctypes.CDLL('libX11.so.6')
x.XOpenDisplay.restype = ctypes.c_void_p
x.XDefaultRootWindow.argtypes = [ctypes.c_void_p]; x.XDefaultRootWindow.restype = ctypes.c_ulong
d = x.XOpenDisplay(None)
v = [ctypes.c_int() for _ in range(6)]; w = [ctypes.c_ulong(), ctypes.c_ulong()]
x.XQueryPointer.argtypes = [ctypes.c_void_p, ctypes.c_ulong] + [ctypes.c_void_p] * 7
x.XQueryPointer(d, x.XDefaultRootWindow(d), ctypes.byref(w[0]), ctypes.byref(w[1]), *[ctypes.byref(i) for i in v[:5]])
print(v[0].value, v[1].value)
EOF`);
  const press = async (page) => {
    const frame = page.frames().find((f) => f.url().includes('vnc_lite.html'));
    await frame.evaluate(async () => {
      const RFB = (await import('./core/rfb.js')).default;
      const q = new URLSearchParams(location.search);
      const path = q.get('path') || 'websockify';
      const other = document.body.appendChild(document.createElement('div'));
      const rfb = new RFB(other, `${location.protocol.replace('http', 'ws')}//${location.host}/${path}`);
      await new Promise((ok) => rfb.addEventListener('connect', ok));
      RFB.messages.pointerEvent(rfb._sock, 123, 77, 0);
      await new Promise((ok) => setTimeout(ok, 1500));
      rfb.disconnect();
      other.remove();
    });
  };
  const still = pointer();
  expect(still).toMatch(/^\d+ \d+$/);
  await press(guest);
  expect(pointer()).toBe(still);
  await pane(owner, 'browser');
  await expect.poll(() => owner.frames().some((f) => f.url().includes('vnc_lite.html'))).toBe(true);
  await press(owner);
  expect(pointer()).toBe('123 77');
  await expect(seen.locator('#statusText')).toContainText('Connected'); // still watching
  await guest.screenshot({ path: test.info().outputPath('agent-view-guest.png') });
});

test('a restart of the host mid-session heals by itself', async () => {
  docker('stop', '-t', '2', `${NAME}-hub`);
  await expect(notice()).toContainText(`Trying to reach ${HUB}`, { timeout: 30_000 });
  docker('start', `${NAME}-hub`);
  await expect(notice()).toBeHidden({ timeout: 90_000 });
  await watchingWorks(60_000);
});

test('the page says when the owner\'s machine drops out, and recovers', async () => {
  test.setTimeout(300_000);
  // Frozen, not stopped: nothing announces it, like a laptop losing its wifi.
  docker('pause', `${NAME}-owner`);
  try {
    await expect(notice()).toContainText(`Owner's laptop is not connected to ${HUB} right now`, { timeout: 150_000 });
  } finally {
    docker('unpause', `${NAME}-owner`);
  }
  await expect(notice()).toBeHidden({ timeout: 120_000 });
  await watchingWorks(60_000);
});

test('a different version gives a warning that can be closed', async () => {
  await guest.route('**/api/portal', async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...(await response.json()), version: '0.0.1' } });
  });
  await guest.reload();
  await expect(notice()).toContainText("Owner's laptop runs swe-swe");
  await watchingWorks(); // it blocks nothing
  await notice().getByRole('button').click();
  await expect(notice()).toBeHidden();
  await guest.unroute('**/api/portal');
});

test('unsharing and ending are told apart', async () => {
  await share(false);
  await expect(gone()).toContainText("still running on Owner's laptop, but it is not shared any more");
  await share(true);
  await expect(async () => {
    await guest.goto('/');
    await expect(card()).toBeVisible({ timeout: 2000 });
  }).toPass({ timeout: 20_000 });
  await openAsGuest();
  await watchingWorks();
  await owner.request.post(`/api/session/${id}/end`);
  await expect(gone()).toContainText("It has ended on Owner's laptop", { timeout: 30_000 });
});

test('recordings of shared sessions are on every homepage', async () => {
  const recording = async (page, name) => {
    const { recordings } = await (await page.request.get('/api/recording/list')).json();
    return recordings.find((r) => r.name === name)?.uuid;
  };
  // The page is there before the server has made its session.
  const shareNew = (page, uuid) => expect(() => post(page, `/api/portal/share?session=${uuid}`, { shared: true })).toPass();
  const listed = (page, uuid) => page.locator(`[data-team-recording-uuid="${uuid}"]`);
  // The owner's, whose session ended above, and one of the host's own.
  const rec = await recording(owner, 'portal-e2e');
  const hubId = await openSessionViaPost(hub, { assistant: 'shell', session: 'terminal', name: 'hub-e2e' });
  await hub.locator('.terminal-ui__terminal').waitFor();
  await type(hub, 'echo from-the-hub');
  await shareNew(hub, hubId);
  const hubRec = await recording(hub, 'hub-e2e');
  // And one that is unticked before its end.
  const privateId = await openSessionViaPost(owner, { assistant: 'shell', session: 'terminal', name: 'private-e2e' });
  await owner.locator('.terminal-ui__terminal').waitFor();
  await shareNew(owner, privateId);
  await post(owner, `/api/portal/share?session=${privateId}`, { shared: false });
  const privateRec = await recording(owner, 'private-e2e');
  for (const page of [hub, owner, guest]) await page.goto('/');
  await expect(listed(guest, hubRec)).toHaveCount(0); // still running
  await hub.request.post(`/api/session/${hubId}/end`);
  await owner.request.post(`/api/session/${privateId}/end`);

  for (const page of [hub, guest]) await expect(listed(page, rec)).toContainText("On Owner's laptop");
  for (const page of [owner, guest]) await expect(listed(page, hubRec)).toContainText('On Hub');
  await expect(guest.locator('#team-recordings-title')).toHaveText(`Recordings shared on ${HUB}`);
  await expect(listed(owner, rec)).toHaveCount(0); // among its own, not here
  await guest.waitForTimeout(6000); // two rounds of the lists
  await expect(guest.locator('[data-team-recording-uuid]')).toHaveCount(2);
  expect((await guest.request.get(`/recording/${privateRec}`)).status()).toBe(404);
  await guest.locator('#team-recordings').scrollIntoViewIfNeeded();
  await guest.screenshot({ path: test.info().outputPath('team-recordings.png') });
  await guest.setViewportSize({ width: 390, height: 844 });
  await guest.locator('#team-recordings').scrollIntoViewIfNeeded();
  await guest.screenshot({ path: test.info().outputPath('team-recordings-phone.png') });
  await guest.setViewportSize({ width: 1280, height: 720 });

  await listed(guest, rec).getByRole('link', { name: 'Chat' }).click();
  if (process.env.E2E_AGENT_CHAT_BIN) {
    await expect(guest.locator('.bubble.guest', { hasText: 'typed by the guest' })).toContainText('Ann, a guest - not sent to the agent');
    await expect(guest.locator('.bubble.user', { hasText: 'typed by the owner' })).toBeVisible();
    await expect(guest.locator('.guest-edit summary')).toHaveText(/ edited e2e-notes\.txt, undone$/);
  }
  await guest.screenshot({ path: test.info().outputPath('team-recording-chat.png') });

  // What the owner's machine sends is only data here, also if it was modified.
  const page = await guest.request.get(`/recording/${rec}/chat.events.jsonl`);
  expect(page.headers()['content-type']).toBe('application/x-ndjson');
  expect(page.headers()['x-content-type-options']).toBe('nosniff');
  const evil = "javascript:void(window.ran=(window.opener||window).ran=1)";
  await guest.route('**/chat.events.jsonl', (route) => route.fulfill({ body: [
    { type: 'agentMessage', text: `<img src=x onerror="window.ran=1"> [a](${evil}) <a href="${evil}">b</a> last` },
    { type: 'userMessage', text: 'files', files: [
      { name: 'link', url: evil, type: 'text/plain' },
      { name: 'picture', url: evil, type: 'image/png' },
      { name: 'fine', url: 'https://example.com/fine.txt', type: 'text/plain' },
    ] },
  ].map((e) => JSON.stringify(e)).join('\n') }));
  await guest.reload();
  await expect(guest.locator('.bubble.agent')).toContainText('last');
  await expect(guest.locator('.file-attachments')).toContainText('linkpicturefine');
  await expect(guest.locator('.file-attachments a')).toHaveCount(1);
  await expect(guest.locator('.file-attachments img')).toHaveCount(0);
  // And were one to get past that, the page's policy still stops it.
  await guest.evaluate(() => {
    const div = document.createElement('div');
    div.innerHTML = '<img src="/no-such-picture" onerror="window.ran=1">';
    document.body.append(div);
  });
  await guest.waitForTimeout(1000);
  expect(await guest.evaluate(() => window.ran)).toBeUndefined();
  await guest.unroute('**/chat.events.jsonl');
  await guest.goto('/');
  const log = guest.waitForResponse((r) => r.url().endsWith('/session.log'));
  await listed(guest, hubRec).getByRole('link', { name: 'Agent' }).click();
  expect(await (await log).text()).toContain('from-the-hub');
  await expect(guest.locator('.xterm').first()).toBeVisible();

  // Anyone stops the sharing: a guest that of the hub's, the owner its own.
  await guest.goto('/');
  const own = (page, uuid) => page.locator(`.recording-card[data-uuid="${uuid}"]`);
  await owner.goto('/');
  await hub.goto('/');
  await expect(own(owner, rec)).toContainText(`Shared on ${HUB}`);
  await expect(own(owner, privateRec)).not.toContainText('Shared on');
  await expect(own(hub, hubRec)).toContainText(`Shared on ${HUB}`);
  await own(owner, rec).scrollIntoViewIfNeeded();
  await owner.screenshot({ path: test.info().outputPath('own-recording-shared.png') });
  await owner.setViewportSize({ width: 390, height: 844 });
  await own(owner, rec).scrollIntoViewIfNeeded();
  await owner.screenshot({ path: test.info().outputPath('own-recording-shared-phone.png') });
  await owner.setViewportSize({ width: 1280, height: 720 });
  const stop = (card) => card.getByRole('button', { name: 'Stop sharing' }).click();
  await guest.evaluate(() => { window.confirm = () => false; }); // Cancel
  await stop(listed(guest, hubRec));
  await guest.waitForTimeout(4000);
  await expect(listed(guest, hubRec)).toBeVisible();
  await guest.goto('/');
  await stop(listed(guest, hubRec));
  for (const page of [guest, owner]) await expect(listed(page, hubRec)).toHaveCount(0);
  await expect(own(hub, hubRec)).toBeVisible();
  await expect(own(hub, hubRec)).not.toContainText('Shared on');
  expect((await guest.request.get(`/recording/${hubRec}`)).status()).toBe(404);
  expect((await hub.request.get(`/recording/${hubRec}`)).ok()).toBe(true);
  await stop(own(owner, rec));
  await expect(own(owner, rec)).not.toContainText('Shared on');
  for (const page of [guest, hub]) await expect(listed(page, rec)).toHaveCount(0);
  await guest.waitForTimeout(6000); // nor does the next list bring them back
  await expect(guest.locator('[data-team-recording-uuid]')).toHaveCount(0);
});

test('a new join link shuts out the old one, and says so', async () => {
  // The restart above did not log this page out, but its page is old.
  await hub.goto('/');
  await post(hub, '/api/portal/regenerate');
  await guest.goto('/');
  await expect(guest.locator('#team-sessions-list')).toContainText('ask for a new link', { timeout: 45_000 });
});

test('a portal behind mTLS: joining needs a certificate, and says so', async () => {
  const address = process.env.E2E_PORTAL_MTLS_ADDRESS;
  const { join_link: link } = await post(hub, '/api/portal/host', { address, name: 'Hub' });
  expect(link).toContain(`${address}/`); // the port stays in the link
  const status = (page) => page.request.get('/api/portal').then((r) => r.json());
  await post(owner, '/api/portal/join', { link, name: "Owner's laptop" });
  await post(guest, '/api/portal/join', { link, name: "Guest's laptop" });
  await expect.poll(() => status(owner).then((s) => s.status)).toBe('connected');
  await expect.poll(() => status(hub).then((s) => s.boxes.map((b) => b.name))).toEqual(["Owner's laptop"]);
  await guest.goto('/#settings/team');
  await expect(guest.locator('#portal-summary')).toContainText('this portal requires a client certificate, and this machine has none');
  await guest.screenshot({ path: test.info().outputPath('no-client-certificate.png') });

  // The same machine still joins a portal without mTLS.
  const plain = await post(hub, '/api/portal/host', { address: process.env.E2E_PORTAL_ADDRESS, name: 'Hub' });
  await post(guest, '/api/portal/join', { link: plain.join_link, name: "Guest's laptop" });
  await expect.poll(() => status(guest).then((s) => s.status)).toBe('connected');
});
