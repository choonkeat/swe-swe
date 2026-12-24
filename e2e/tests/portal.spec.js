// Team portal across three containers: scripts/e2e-portal.sh starts them and
// makes sure the owner's and the guest's cannot reach each other.

import { test, expect as slowExpect } from '@playwright/test';
import { execFileSync } from 'node:child_process';
import { login, openSessionViaPost, BASE_URL } from './_helpers/sessions.js';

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
  await expect(async () => {
    await show(page, 'agent-terminal'); // another tab may come to the front
    await page.locator('.terminal-ui__terminal .xterm-screen').first().click({ timeout: 2000 });
  }).toPass();
  await page.keyboard.type(text);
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
  await owner.goto('/');
  await owner.locator('#settings-btn').click();
  const name = owner.locator('#portal-name');
  await expect(owner.locator('#portal-name-hint')).toContainText('your team sees "owner"'); // its hostname
  for (const [stored, shown] of [['Ann', "Ann's machine"], ['User1234', '']]) {
    await owner.evaluate((n) => localStorage.setItem('swe-swe-username', n), stored);
    await owner.reload();
    await expect(name).toHaveValue(shown);
  }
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
  await expect(guest.locator('#team-sessions-list')).toContainText(`Nobody on ${HUB} is sharing`);
  await share(true);
  await expect(card()).toContainText("On Owner's laptop", { timeout: 15_000 });
});

test('renaming a machine keeps everyone connected', async () => {
  const since = async () => (await (await owner.request.get('/api/portal')).json()).boxes[0].since;
  const before = await since();
  await owner.goto('/');
  await owner.locator('#settings-btn').click();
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

test('the guest types in the terminal and chats', async () => {
  await openAsGuest();
  await typingWorks();
  await expect(notice()).toBeHidden(); // same version everywhere

  // An agent starts its chat server itself; here the shell stands in for it.
  const local = process.env.E2E_AGENT_CHAT_BIN;
  await type(guest, `(sleep 3600 | ${local ? '/tmp/agent-chat' : 'swe-npx -y @choonkeat/agent-chat'} >/dev/null 2>&1) &`);
  const [guestChat, ownerChat] = [guest, owner].map((p) => p.frameLocator('.terminal-ui__agent-chat-iframe'));
  await expect(guestChat.locator('#chat-input')).toBeVisible({ timeout: 90_000 });
  await guestChat.locator('#chat-input').fill('hello from the guest');
  await guestChat.locator('#chat-input').press('Enter');
  await expect(ownerChat.getByText('hello from the guest').first()).toBeVisible();
  // The owner's server tells an idle agent about the message by typing in its
  // terminal, which is a shell here. Let that finish before typing more.
  await expect.poll(() => terminalText(owner)).toContain('command not found');

  if (!local) return; // the published agent-chat may not show names yet
  const bubble = (chat, text) => chat.locator('.bubble.user', { hasText: text });
  const says = async (chat, text) => {
    await chat.locator('#chat-input').fill(text);
    await chat.locator('#chat-input').press('Enter');
    for (const c of [guestChat, ownerChat]) await expect(bubble(c, text)).toBeVisible();
  };
  const from = async (text, label) => {
    for (const c of [guestChat, ownerChat]) await expect(bubble(c, text).locator('.bubble-from')).toHaveText(label ? [label] : []);
  };
  await from('hello from the guest', "from Guest's laptop");
  await says(ownerChat, 'typed by the owner');
  await from('typed by the owner', null);
  await post(guest, '/api/portal/name', { name: 'Spare laptop' });
  await expect(async () => {
    const text = `renamed ${Date.now()}`; // the name takes a moment to get there
    await says(guestChat, text);
    await expect(bubble(ownerChat, text).locator('.bubble-from')).toHaveText('from Spare laptop', { timeout: 1000 });
  }).toPass();
  await from('hello from the guest', "from Guest's laptop");
  await post(guest, '/api/portal/name', { name: "Guest's laptop" });
  for (const [page, who] of [[owner, 'owner'], [guest, 'guest']]) {
    await page.screenshot({ path: test.info().outputPath(`chat-${who}.png`) });
  }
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

  const files = await pane(guest, 'files');
  await expect(files.contentFrame().getByText('e2e-notes.txt').first()).toBeVisible({ timeout: 60_000 });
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

test('a new join link shuts out the old one, and says so', async () => {
  // The restart above did not log this page out, but its page is old.
  await hub.goto('/');
  await post(hub, '/api/portal/regenerate');
  await guest.goto('/');
  await expect(guest.locator('#team-sessions-list')).toContainText('ask for a new link', { timeout: 45_000 });
});
