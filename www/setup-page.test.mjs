/**
 * Browser tests for the setup page (www/index.html).
 *
 * The page had none: every answer to "My browser can reach it by" changed the
 * generated script and which consequence boxes showed, with nothing checking
 * either. These drive the real page in a real browser -- the logic is inline
 * <script> in the HTML, so there is no module to unit-test.
 *
 * Run with: node --test www/setup-page.test.mjs   (or `make test-www`)
 *
 * Skips, rather than fails, when Playwright or a launchable chromium is
 * missing, so `make test` stays green on a machine set up only for Go.
 */

import { test, before, after } from 'node:test';
import assert from 'node:assert';
import { spawn } from 'node:child_process';
import net from 'node:net';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const CHROMIUM = process.env.CHROMIUM_BIN || '/usr/bin/chromium';

// index.mjs, not index.js: the CJS entry has no named exports.
let chromium = null;
try {
    const pw = await import(pathToFileURL(path.join(__dirname, '..', 'e2e', 'node_modules', 'playwright', 'index.mjs')).href);
    chromium = pw.chromium || (pw.default && pw.default.chromium) || null;
} catch {
    chromium = null;
}

async function freePort() {
    return new Promise((resolve, reject) => {
        const srv = net.createServer();
        srv.on('error', reject);
        srv.listen(0, '127.0.0.1', () => {
            const { port } = srv.address();
            srv.close(() => resolve(port));
        });
    });
}

let server = null;
let browser = null;
let base = '';
let skipReason = chromium ? '' : 'playwright not installed (run npm install in e2e/)';

before(async () => {
    if (skipReason) return;
    const port = await freePort();
    base = `http://127.0.0.1:${port}/`;
    server = spawn(process.execPath, [path.join(__dirname, 'serve.cjs')], {
        env: { ...process.env, PORT: String(port) },
        stdio: 'ignore',
    });
    // serve.cjs binds synchronously on start; poll until it answers.
    for (let i = 0; i < 50; i++) {
        try {
            const r = await fetch(base);
            if (r.ok) break;
        } catch { /* not up yet */ }
        await new Promise((r) => setTimeout(r, 100));
    }
    try {
        browser = await chromium.launch({ executablePath: CHROMIUM, args: ['--no-sandbox', '--disable-gpu'] });
    } catch (e) {
        skipReason = `no launchable chromium at ${CHROMIUM}: ${e.message}`;
    }
});

after(async () => {
    if (browser) await browser.close();
    if (server) server.kill();
});

// One page per test: the password is generated per load, so a test that
// compares two scripts has to compare them within the same load.
async function openPage() {
    const page = await browser.newPage();
    await page.goto(base, { waitUntil: 'domcontentloaded' });
    await page.waitForFunction(() => !!document.getElementById('script-out').textContent);
    return page;
}

async function pick(page, value) {
    await page.click(`#reach-${value}`);
}

async function snapshot(page) {
    return page.evaluate(() => ({
        script: document.getElementById('script-out').textContent,
        note: document.getElementById('script-note').textContent,
        versionNote: !document.getElementById('version-note').hidden,
        wildcard: !document.getElementById('wildcard-yes').hidden,
        oneport: !document.getElementById('oneport-yes').hidden,
        tunnelSteps: !document.getElementById('tunnel-steps').hidden,
    }));
}

test('anyport: the plain four-line laptop script, no extra notes', async (t) => {
    if (skipReason) return t.skip(skipReason);
    const page = await openPage();
    const s = await snapshot(page);
    assert.match(s.script, /swe-swe up/);
    assert.ok(!s.script.includes('swe-swe init'), 'the ordinary path needs no init line');
    assert.ok(!s.script.includes('SWE_PUBLIC_HOSTNAME'), 'no wildcard hostname on the ordinary path');
    assert.strictEqual(s.versionNote, false);
    assert.strictEqual(s.wildcard, false);
    assert.strictEqual(s.oneport, false);
    assert.strictEqual(s.tunnelSteps, false);
    await page.close();
});

test('wildcard: adds SWE_PUBLIC_HOSTNAME and shows its own box', async (t) => {
    if (skipReason) return t.skip(skipReason);
    const page = await openPage();
    await pick(page, 'wildcard');
    const s = await snapshot(page);
    assert.match(s.script, /SWE_PUBLIC_HOSTNAME=/);
    assert.strictEqual(s.wildcard, true);
    assert.strictEqual(s.oneport, false);
    assert.strictEqual(s.tunnelSteps, false);
    await page.close();
});

test('tailscale: nothing added to the script, no consequence boxes', async (t) => {
    if (skipReason) return t.skip(skipReason);
    const page = await openPage();
    await pick(page, 'tailscale');
    const s = await snapshot(page);
    assert.ok(!s.script.includes('SWE_PUBLIC_HOSTNAME'));
    assert.strictEqual(s.wildcard, false);
    assert.strictEqual(s.oneport, false);
    assert.strictEqual(s.tunnelSteps, false);
    await page.close();
});

test('tunnel: the once-per-boot browser steps appear', async (t) => {
    if (skipReason) return t.skip(skipReason);
    const page = await openPage();
    await pick(page, 'tunnel');
    const s = await snapshot(page);
    assert.strictEqual(s.tunnelSteps, true);
    assert.strictEqual(s.wildcard, false);
    assert.strictEqual(s.oneport, false);
    await page.close();
});

// swe-swe would FIND the same-origin route by itself here, so this answer was
// once the plain script. It now hands out SWE_SINGLE_PORT=1, which is the
// difference between finding the route and being told: nothing binds the
// per-session proxy ports, and no pane waits out a reachability probe first.
test('oneport: hands out --single-port, which anyport does not', async (t) => {
    if (skipReason) return t.skip(skipReason);
    const page = await openPage();
    const anyport = await snapshot(page);
    assert.ok(!anyport.script.includes('--single-port'), 'a box where every port works must not be told otherwise');

    await pick(page, 'oneport');
    const s = await snapshot(page);
    assert.match(s.script, /swe-swe init --single-port/);
    assert.strictEqual(s.oneport, true, 'the consequence box must be shown');
    assert.strictEqual(s.wildcard, false);
    assert.strictEqual(s.tunnelSteps, false);
    await page.close();
});

// The setting only reaches the server through `swe-swe up`, and on a box that
// was never initialised there is nothing for it to reach. So the answer has to
// carry the init line too, which the plain laptop script does not have.
// The flag belongs to init, not to the run: it decides what the generated
// setup forwards. Setting it at run time would leave a hundred ports
// forwarded to listeners that are no longer there.
test('oneport: the flag is on the init line, not the run line', async (t) => {
    if (skipReason) return t.skip(skipReason);
    const page = await openPage();
    await pick(page, 'oneport');
    const s = await snapshot(page);
    const initLine = s.script.split('\n').find((l) => l.includes('swe-swe init'));
    assert.ok(initLine && initLine.includes('--single-port'), `init line carries the flag, got: ${initLine}`);
    assert.ok(!s.script.includes('SWE_SINGLE_PORT='), 'no run-time variable is needed once init knows');
    await page.close();
});

test('oneport: the consequence box names what is lost, not just what works', async (t) => {
    if (skipReason) return t.skip(skipReason);
    const page = await openPage();
    await pick(page, 'oneport');
    const text = await page.evaluate(() => document.getElementById('oneport-yes').textContent);
    assert.match(text, /Agent View/, 'the live Agent View is the pane this answer turns on');
    assert.match(text, /without logging in|no-login|login-free/i, 'the public app address is the thing you give up');
    assert.match(text, /neither forwarded nor opened|not (opened|bound)/i, 'the flag is what stops the extra ports existing at all');
    await page.close();
});

test('oneport on a host-native box: the flag rides along there too', async (t) => {
    if (skipReason) return t.skip(skipReason);
    const page = await openPage();
    await page.click('#have-agents');
    await pick(page, 'oneport');
    const s = await snapshot(page);
    assert.match(s.script, /--single-port/);
    assert.match(s.script, /--runtime=host/, 'the host-native init flag is still there');
    await page.close();
});

// There is one kind of script and one version: the published release,
// run by hand. Neither used to be a given -- the page offered a start-up
// script and a pre-release.
test('the script is the published release, run by hand', async (t) => {
    if (skipReason) return t.skip(skipReason);
    const page = await openPage();
    await pick(page, 'oneport');
    const s = await snapshot(page);
    assert.match(s.script, /npx -y swe-swe@latest'/);
    assert.ok(!s.script.includes('@next'), 'no pre-release');
    assert.ok(!s.script.includes('nohup'), 'no start-up script');
    const gone = await page.evaluate(() => !document.getElementById('run-mode') && !document.getElementById('source-mode'));
    assert.strictEqual(gone, true, 'no choice left to make');
    await page.close();
});

test('an old address asking for a pre-release start-up script still gets the release, by hand', async (t) => {
    if (skipReason) return t.skip(skipReason);
    const page = await browser.newPage();
    await page.goto(base + '#source=next&mode=startup', { waitUntil: 'domcontentloaded' });
    await page.waitForFunction(() => !!document.getElementById('script-out').textContent);
    const s = await snapshot(page);
    assert.match(s.script, /npx -y swe-swe@latest'/);
    assert.ok(!s.script.includes('nohup'));
    await page.close();
});

// Every answer is kept in the address after "#", so a reload (or a copied
// link) comes back with the same answers and the same script. The password
// is not: an address ends up in history and in links people share.
test('answers survive a reload through the # part of the address', async (t) => {
    if (skipReason) return t.skip(skipReason);
    const page = await openPage();
    await page.click('#have-agents');
    await page.click('.pill[data-agent="codex"]');
    await page.uncheck('#c-node');
    await page.uncheck('#c-browsertools');
    await page.check('input[name="browser-fallback"][value="remote"]');
    await page.fill('#c-browser-addr', 'http://browser-box:9333');
    await page.check('#c-browser-noinbound');
    await pick(page, 'oneport');

    const pw = await page.evaluate(() => {
        const m = document.getElementById('script-out').textContent.match(/SWE_SWE_PASSWORD='([A-Za-z0-9]+)'/);
        return m && m[1];
    });
    const mask = (s) => s.split(pw).join('PASSWORD');
    const before = mask((await snapshot(page)).script);
    const hash = await page.evaluate(() => location.hash);
    assert.ok(hash.length > 1, 'the answers are in the address');
    assert.ok(!hash.includes(pw), 'the password is not in the address');

    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.waitForFunction(() => !!document.getElementById('script-out').textContent);
    const after = await page.evaluate(() => document.getElementById('script-out').textContent);
    assert.strictEqual(after.replace(/SWE_SWE_PASSWORD='[A-Za-z0-9]+'/, "SWE_SWE_PASSWORD='PASSWORD'"), before);

    // ...and the questions show those answers, not the defaults.
    const controls = await page.evaluate(() => ({
        have: document.getElementById('have-agents').checked,
        codex: document.querySelector('.pill[data-agent="codex"]').getAttribute('aria-pressed'),
        node: document.getElementById('c-node').checked,
        tools: document.getElementById('c-browsertools').checked,
        fallback: document.querySelector('input[name="browser-fallback"]:checked').value,
        addr: document.getElementById('c-browser-addr').value,
        noinbound: document.getElementById('c-browser-noinbound').checked,
        reach: document.getElementById('reach-oneport').checked,
    }));
    assert.deepStrictEqual(controls, {
        have: true, codex: 'true', node: false, tools: false, fallback: 'remote',
        addr: 'http://browser-box:9333', noinbound: true, reach: true,
    });
    await page.close();
});

test('the untouched page keeps a bare address', async (t) => {
    if (skipReason) return t.skip(skipReason);
    const page = await openPage();
    assert.strictEqual(await page.evaluate(() => location.hash), '');
    await page.close();
});

// Someone on a hosted box only ever gets a web address; "one fixed port" is
// a word they do not have. The answer has to be recognisable from what they
// were given.
test('oneport is described as the one web address you were given, not as a port', async (t) => {
    if (skipReason) return t.skip(skipReason);
    const page = await openPage();
    const label = await page.evaluate(() => document.querySelector('label[for="reach-oneport"]').textContent);
    const note = await page.evaluate(() => document.querySelector('label[for="reach-oneport"]').parentElement.querySelector('.q-note').textContent);
    assert.ok(!/port/i.test(label), `label should not lean on "port": ${label}`);
    assert.match(label, /web address/i);
    assert.match(note, /https:\/\//, 'shows what such an address looks like');
    await page.close();
});

// Running the page's script a second time used to stop at "Project already
// initialized", and the box silently kept its old setup. The init line has to
// work on the first run and every run after, with the page's answers winning:
// "ignore" (use the flags given, over any saved ones) does both, where
// "reuse" fails on a project that was never set up.
test('the init line can be run again and again', async (t) => {
    if (skipReason) return t.skip(skipReason);
    const page = await openPage();
    await pick(page, 'oneport');
    let s = await snapshot(page);
    let initLine = s.script.split('\n').find((l) => l.includes('swe-swe init'));
    assert.match(initLine, /--previous-init-flags=ignore/, initLine);
    assert.match(initLine, /--single-port/, 'the answers still ride along');
    await page.close();
});

// "Keep it running" wraps `swe-swe up` in a loop. Unticked, the page must give
// exactly the script it gave before the box existed.
const KEEP = '#c-keep-running';
const LOOP_MESSAGE = "  echo 'Restarting in 10 seconds. Press Ctrl-C now to stop.'";

async function maskedScript(page) {
    const { script } = await snapshot(page);
    return script.replace(/SWE_SWE_PASSWORD='[A-Za-z0-9]+'/, "SWE_SWE_PASSWORD='PW'").split('\n');
}

async function keepHelp(page) {
    return page.evaluate(() => document.getElementById('keep-running-yes').innerText);
}

test('keep running: unticked by default, and unticking gives the old script back', async (t) => {
    if (skipReason) return t.skip(skipReason);
    const page = await openPage();
    assert.strictEqual(await page.isChecked(KEEP), false);
    assert.deepStrictEqual(await maskedScript(page), [
        "alias swe-swe='npx -y swe-swe@latest'",
        '# cd /path/to/project',
        "SWE_SWE_PASSWORD='PW' swe-swe up",
        '',
        '# then open http://localhost:1977',
    ]);
    assert.strictEqual(await page.isVisible('#keep-running-yes'), false);

    for (const have of ['#have-docker', '#have-agents']) {
        await page.click(have);
        await pick(page, 'oneport');
        const before = await maskedScript(page);
        assert.ok(!before.join('\n').includes('while true'));
        await page.check(KEEP);
        assert.ok((await maskedScript(page)).join('\n').includes('while true'));
        await page.uncheck(KEEP);
        assert.deepStrictEqual(await maskedScript(page), before);
    }
    await page.close();
});

test('keep running, Docker, nothing else changed', async (t) => {
    if (skipReason) return t.skip(skipReason);
    const page = await openPage();
    await page.check(KEEP);
    assert.deepStrictEqual(await maskedScript(page), [
        '# cd /path/to/project',
        "export SWE_SWE_PASSWORD='PW'",
        'export SWE_SWE_AUTO_UPGRADE=1',
        '',
        '# then open http://localhost:1977',
        'while true; do',
        '  npx -y swe-swe@latest up',
        LOOP_MESSAGE,
        '  sleep 10',
        'done',
    ]);
    assert.strictEqual((await snapshot(page)).note, '', 'no longer the ordinary instructions');
    await page.close();
});

// init stamps the new version on the config, so after a re-run `up` sees
// nothing to upgrade and would start the old image. --build covers that.
test('keep running, Docker with flags: init once before the loop, up builds', async (t) => {
    if (skipReason) return t.skip(skipReason);
    const page = await openPage();
    await pick(page, 'oneport');
    await page.check(KEEP);
    assert.deepStrictEqual(await maskedScript(page), [
        '# cd /path/to/project',
        'npx -y swe-swe@latest init --single-port --previous-init-flags=ignore',
        '',
        "export SWE_SWE_PASSWORD='PW'",
        'export SWE_PORT=1977',
        'export SWE_SWE_AUTO_UPGRADE=1',
        'while true; do',
        '  npx -y swe-swe@latest up --build',
        LOOP_MESSAGE,
        '  sleep 10',
        'done',
    ]);
    await page.close();
});

test('keep running, no Docker, Node, a browser elsewhere', async (t) => {
    if (skipReason) return t.skip(skipReason);
    const page = await openPage();
    await page.click('#have-agents');
    await page.uncheck('#c-browsertools');
    await page.check('input[name="browser-fallback"][value="remote"]');
    await page.check('#c-browser-noinbound');
    const other = await page.textContent('#other-machine-script');
    await page.check(KEEP);
    assert.deepStrictEqual(await maskedScript(page), [
        '# cd /path/to/project',
        'npx -y swe-swe@latest init --runtime=host --previous-init-flags=ignore',
        '',
        "export SWE_SWE_PASSWORD='PW'",
        'export SWE_PORT=1977',
        'export SWE_AGENT_VIEW=http://browser-box:9333',
        'export SWE_AGENT_VIEW_TUNNEL=1',
        'while true; do',
        '  npx -y swe-swe@latest up',
        LOOP_MESSAGE,
        '  sleep 10',
        'done',
    ]);
    assert.strictEqual(await page.textContent('#other-machine-script'), other);
    await page.close();
});

// The download comes after the sleep: the copy installed at the top starts
// first, and a failed download falls through to the copy already there.
test('keep running, no Docker, no Node: downloads again before each restart', async (t) => {
    if (skipReason) return t.skip(skipReason);
    const page = await openPage();
    await page.click('#have-agents');
    await page.uncheck('#c-node');
    await page.uncheck('#c-browsertools');
    await page.check(KEEP);
    const install = 'curl -fsSL https://raw.githubusercontent.com/choonkeat/swe-swe/main/install.sh | sh';
    assert.deepStrictEqual(await maskedScript(page), [
        install,
        'export PATH="$HOME/.local/bin:$PATH"',
        'sudo apt-get install -y chromium xvfb x11vnc novnc websockify',
        '',
        '# cd /path/to/project',
        'swe-swe init --runtime=host --previous-init-flags=ignore',
        '',
        "export SWE_SWE_PASSWORD='PW'",
        'export SWE_PORT=1977',
        'while true; do',
        '  swe-swe up',
        LOOP_MESSAGE,
        '  sleep 10',
        '  ' + install,
        'done',
    ]);
    await page.close();
});

test('keep running: the help says how to upgrade this kind of setup', async (t) => {
    if (skipReason) return t.skip(skipReason);
    const page = await openPage();
    await page.check(KEEP);
    let help = await keepHelp(page);
    assert.match(help, /npx -y swe-swe@latest down/);
    assert.match(help, /only restarts the same version/);
    assert.match(help, /systemd/);
    assert.ok(!/tunnel/i.test(help));

    await pick(page, 'tunnel');
    assert.match(await keepHelp(page), /paste your tunnel lines again/i);

    await page.click('#have-agents');
    help = await keepHelp(page);
    assert.match(help, /comes back by itself/);
    assert.ok(!help.includes('swe-swe@latest down'), '`down` does nothing without Docker');
    await page.close();
});

test('keep running survives a reload', async (t) => {
    if (skipReason) return t.skip(skipReason);
    const page = await openPage();
    await page.check(KEEP);
    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.waitForFunction(() => !!document.getElementById('script-out').textContent);
    assert.strictEqual(await page.isChecked(KEEP), true);
    assert.ok((await snapshot(page)).script.includes('while true'));
    await page.close();
});
