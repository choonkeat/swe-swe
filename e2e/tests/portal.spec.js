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

// The guest types a sum; the owner's terminal shows the answer.
let sums = 0;
async function typingWorks(timeout = 20_000) {
  const n = 1000 + ++sums;
  await type(guest, `echo sum-$((${n}*3))-`);
  for (const page of [guest, owner]) {
    await expect.poll(() => terminalText(page), { timeout }).toContain(`sum-${n * 3}-`);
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
  await openAsGuest();
  await guest.evaluate(() => localStorage.setItem('swe-swe-creds:git.example.com',
    JSON.stringify({ username: 'ann-login', token: 'old-token', name: 'Ann', email: 'ann@example.com' })));
  await guest.locator('settings-gear button').first().click();
  await guest.locator('.settings-panel__nav-item[data-tab="git"]').click();
  await expect(guest.locator('#settings-cred-host')).toHaveValue('git.example.com');
  await expect(guest.locator('#settings-cred-email')).toHaveValue('repo-owner@example.com');
  await guest.locator('#settings-cred-token').fill('new-token');
  await guest.locator('#settings-cred-save').click();
  await expect(guest.locator('#settings-cred-status')).toContainText('Stored on server for: git.example.com');
  expect(await guest.evaluate(() => JSON.parse(window.sweSecrets.getItem('swe-swe-creds:git.example.com'))))
    .toEqual({ username: 'ann-login', token: 'new-token', name: 'Ann', email: 'ann@example.com' });
  await guest.keyboard.press('Escape');
});

// Pages send saved secrets by themselves only on https or localhost, and
// browsers encrypt only there too, so the guest's box is put on localhost.
test('a teammate\'s session does not get the secrets saved here', async ({ browser }) => {
  const { hostname, port } = new URL(GUEST);
  const forward = net.createServer((from) => {
    const to = net.connect(port, hostname);
    for (const [a, b] of [[from, to], [to, from]]) a.on('error', () => b.destroy()).pipe(b);
  });
  await new Promise((resolve) => forward.listen(0, '127.0.0.1', resolve));
  const context = await browser.newContext({ baseURL: `http://localhost:${forward.address().port}`, storageState: { cookies: [], origins: [] } });
  try {
    const page = await context.newPage();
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
  } finally {
    await context.close();
    forward.close();
  }
});

test('the guest types in the terminal and chats', async () => {
  await openAsGuest();
  await typingWorks();
  await expect(notice()).toBeHidden(); // same version everywhere
  // Saved git logins: the agent is to get the email, and nothing else.
  await guest.evaluate(() => localStorage.setItem('swe-swe-creds:git.example.com',
    JSON.stringify({ username: 'ann-login', token: 'ann-token', email: ' ann@example.com ' })));
  await owner.evaluate(() => localStorage.setItem('swe-swe-creds:git.example.com',
    JSON.stringify({ username: 'ben-login', token: 'ben-token', email: 'ben@example.com' })));

  // An agent starts its chat server itself; here the shell stands in for it.
  const local = process.env.E2E_AGENT_CHAT_BIN;
  // What is added to /tmp/agent-in reaches it as if from the agent.
  await type(guest, `: > /tmp/agent-in; (tail -f /tmp/agent-in | ${local ? '/tmp/agent-chat' : 'swe-npx -y @choonkeat/agent-chat'} >/tmp/agent-out 2>/dev/null) &`);
  const [guestChat, ownerChat] = [guest, owner].map((p) => p.frameLocator('.terminal-ui__agent-chat-iframe'));
  await expect(guestChat.locator('#chat-input')).toBeVisible({ timeout: 90_000 });
  await guestChat.locator('#chat-input').fill('hello from the guest');
  await guestChat.locator('#chat-input').press('Enter');
  await expect(ownerChat.getByText('hello from the guest').first()).toBeVisible();
  // The owner's server tells an idle agent about the message by typing in its
  // terminal, which is a shell here. Let that finish before typing more.
  await expect.poll(() => terminalText(owner)).toContain('command not found');

  if (!local) return; // the published agent-chat may not know people yet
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
  let before;
  await expect(async () => {
    const now = await terminalText(owner);
    const same = now === before;
    before = now;
    expect(same && /\$\s*$/.test(now)).toBe(true);
  }).toPass({ intervals: [5000] });
  for (const page of [owner, guest]) await page.reload();
  await check();

  // The agent reads them: the guest's come with an email, the owner's do not.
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
  expect(heard).toMatch(/Another user, Ann <ann@example\.com>, said:\s+typed by the guest/);
  expect(heard).toContain('typed by the owner');
  expect(heard).not.toMatch(/ben@example|-login|-token/);
  // Nobody sees it in the chat.
  for (const c of [guestChat, ownerChat]) expect(await c.locator('html').innerHTML()).not.toContain('ann@example.com');
});

test('Preview and Files show the owner\'s', async () => {
  await type(guest, 'python3 -m http.server $PORT >/dev/null 2>&1 &');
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
  await type(guest, 'curl -s -X POST "http://localhost:$SWE_SERVER_PORT/api/session/$SESSION_UUID/browser/start?key=$MCP_AUTH_KEY"; echo');
  await guest.waitForFunction(() => window.terminalUI.browserStarted === true, null, { timeout: 120_000 });
  const view = await pane(guest, 'browser');
  await expect(view.contentFrame().locator('canvas').first()).toBeVisible({ timeout: 120_000 });
});

test('a restart of the host mid-session heals by itself', async () => {
  docker('stop', '-t', '2', `${NAME}-hub`);
  await expect(notice()).toContainText(`Trying to reach ${HUB}`, { timeout: 30_000 });
  docker('start', `${NAME}-hub`);
  await expect(notice()).toBeHidden({ timeout: 90_000 });
  await typingWorks(60_000);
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
  await typingWorks(60_000);
});

test('a different version gives a warning that can be closed', async () => {
  await guest.route('**/api/portal', async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...(await response.json()), version: '0.0.1' } });
  });
  await guest.reload();
  await expect(notice()).toContainText("Owner's laptop runs swe-swe");
  await typingWorks(); // it blocks nothing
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
  await typingWorks();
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
  await expect(guest.getByText('hello from the guest').first()).toBeVisible();
  await guest.screenshot({ path: test.info().outputPath('team-recording-chat.png') });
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
