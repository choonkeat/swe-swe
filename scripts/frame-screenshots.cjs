// Draws the website's browser window (.shot-window in www/index.html) into the
// README's screenshots, because GitHub drops the CSS the website uses for it.
// Reads the plain captures in www/images/, writes docs/images/. Run it after
// retaking them:
//   node scripts/frame-screenshots.cjs
// Needs Playwright (npm install in e2e/, or PLAYWRIGHT_DIR=/path/to/playwright).
const fs = require('fs');
const path = require('path');

const root = path.join(__dirname, '..');
const { chromium } = require(process.env.PLAYWRIGHT_DIR || path.join(root, 'e2e', 'node_modules', 'playwright'));
const shots = ['assistant', 'team-portal', 'shared-session'];

async function frame(browser, css, name, theme) {
  const png = fs.readFileSync(path.join(root, 'www', 'images', `${name}-${theme}.png`));
  // The window is 94.5% of the frame: size the frame to keep the capture's own pixels.
  const width = png.readUInt32BE(16) / 2 / 0.945;
  const page = await browser.newPage({ viewport: { width: Math.ceil(width), height: 1400 }, deviceScaleFactor: 2 });
  await page.setContent(`<html data-theme="${theme}"><style>${css}
    html, body { background: none; }
    .shot-frame { width: ${width}px; }
    /* Room for the whole shadow, as in swe-swe-screenshot.png. */
    .shot-frame .shot-window { margin-bottom: calc(74 * var(--px)); }
    </style><div class="shot"><div class="shot-frame"><div class="shot-window">
    <img src="data:image/png;base64,${png.toString('base64')}"></div></div></div></html>`);
  await page.evaluate(() => document.querySelector('img').decode());
  const out = path.join(root, 'docs', 'images', `${name}-${theme}.png`);
  await page.locator('.shot-frame').screenshot({ path: out, omitBackground: true });
  await page.close();
  console.log(path.relative(root, out));
}

(async () => {
  const css = fs.readFileSync(path.join(root, 'www', 'index.html'), 'utf8').match(/<style>([\s\S]*?)<\/style>/)[1];
  const browser = await chromium.launch({
    executablePath: process.env.CHROMIUM_BIN || '/usr/bin/chromium',
    args: ['--no-sandbox'],
  });
  try {
    await Promise.all(shots.flatMap((name) => ['light', 'dark'].map((theme) => frame(browser, css, name, theme))));
  } finally {
    await browser.close();
  }
})().catch((e) => { console.error(e); process.exit(1); });
