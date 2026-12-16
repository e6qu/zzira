import { chromium } from 'playwright';
import { mkdir, writeFile } from 'node:fs/promises';
import { resolve } from 'node:path';
import { scenes } from '../site/static/demo/scenes.mjs';

const origin = process.env.ZZIRA_URL || 'http://localhost:8080';
const output = resolve(process.argv[2] || 'site/dist');
const browser = await chromium.launch();

try {
  const page = await browser.newPage({ baseURL: origin, viewport: { width: 1440, height: 900 }, colorScheme: 'light' });
  await page.goto('/login');
  await page.getByLabel('Email', { exact: true }).fill('maya@northwind.test');
  await page.getByLabel('Password', { exact: true }).fill('demo1234');
  await page.getByRole('button', { name: 'Log in', exact: true }).click();
  await page.waitForURL('/', { timeout: 10000 });

  async function visit(path) {
    const response = await page.goto(path, { waitUntil: 'load' });
    if (!response?.ok() || new URL(page.url()).pathname === '/login') {
      throw new Error(`Could not capture ${path}`);
    }
    await page.locator('#main-content').waitFor();
    await page.evaluate(() => document.fonts.ready);
    return response.text();
  }

  async function link(locator) {
    const href = await locator.getAttribute('href', { timeout: 10000 });
    if (!href?.startsWith('/')) throw new Error(`Expected a workspace path, got ${href}`);
    return href;
  }

  const paths = Object.fromEntries(scenes.filter(scene => scene.path).map(scene => [scene.id, scene.path]));
  await visit(paths.work);
  paths.board = await link(page.locator('.nav-board'));
  await visit('/dashboards');
  paths.dashboard = await link(page.getByRole('link', { name: 'This sprint', exact: true }));
  await visit('/wiki');
  const engineering = await link(page.getByRole('link', { name: 'Engineering', exact: true }).first());
  await visit(engineering);
  paths.wiki = await link(page.getByRole('link', { name: 'Engineering handbook', exact: true }).first());
  paths.whiteboard = await link(page.getByRole('region', { name: 'Whiteboards', exact: true })
    .getByRole('link', { name: /Payments architecture$/ }));

  const routes = Object.fromEntries(Object.entries(paths).map(([id, path]) => [path, `${id}.html`]));
  Object.assign(routes, {
    '/': 'work.html',
    '/dashboard': 'work.html',
    '/projects/PAY': 'work.html',
    '/dashboards': 'dashboard.html',
    '/wiki': 'wiki.html',
    [engineering]: 'wiki.html',
  });

  await mkdir(resolve(output, 'demo'), { recursive: true });
  await mkdir(resolve(output, 'screenshots'), { recursive: true });

  for (const scene of scenes) {
    const html = await visit(paths[scene.id]);
    if (scene.id === 'whiteboard') await page.locator('[data-whiteboard-object]').first().waitFor();
    if (scene.id !== 'wiki') {
      await page.screenshot({
        path: resolve(output, 'screenshots', `${scene.id}.jpg`),
        type: 'jpeg', quality: 87, animations: 'disabled',
        style: '#sync-banner { visibility: hidden }',
      });
    }
    const endpoints = await page.locator('[data-preview-url], [data-issue-preview], #dashboard-grid[data-content-url]').evaluateAll(nodes =>
      [...new Set(nodes.map(node => node.dataset.previewUrl || node.dataset.issuePreview || node.dataset.contentUrl))]);
    const fragments = {};
    for (const endpoint of endpoints) {
      const response = await page.request.get(endpoint);
      if (!response.ok()) throw new Error(`Could not capture ${endpoint}: ${response.status()}`);
      fragments[endpoint] = await response.text();
    }

    const snapshot = await page.evaluate(renderSnapshot, { html, routes, fragments });
    await writeFile(resolve(output, 'demo', `${scene.id}.html`), snapshot);
    console.log(`Captured ${scene.id} and ${endpoints.length} responses`);
  }
} finally {
  await browser.close();
}

// Runs in Chromium so the browser parses the same HTML as a visitor would.
function renderSnapshot({ html, routes, fragments }) {
  const parse = markup => new DOMParser().parseFromString(markup, 'text/html');
  const appScripts = new Set(['/static/app.js', '/static/dashboards.js', '/static/whiteboard.js']);
  const asset = value => /^\/static\/(?:css|img)\/[a-zA-Z0-9_./-]+(?:\?[^#]*)?$/.test(value) && !value.includes('..')
    ? value.replace('/static/', '../assets/app/') : '';
  const scrub = doc => {
    doc.querySelectorAll('base, iframe, object, embed, meta[http-equiv]').forEach(node => node.remove());
    doc.querySelectorAll('script').forEach(node => {
      const src = node.getAttribute('src') || '';
      if (appScripts.has(src.split('?')[0])) node.setAttribute('src', src.replace('/static/', '../assets/app/'));
      else node.remove();
    });
    doc.querySelectorAll('*').forEach(node => {
      for (const { name } of [...node.attributes]) {
        if (name.startsWith('on') || name.startsWith('hx-') || name.startsWith('data-hx-') ||
            ['srcset', 'ping', 'target', 'formtarget', 'formaction'].includes(name)) node.removeAttribute(name);
      }
    });
    doc.querySelectorAll('link[href], [src]:not(script)').forEach(node => {
      const attr = node.hasAttribute('href') ? 'href' : 'src';
      const url = asset(node.getAttribute(attr));
      if (url) node.setAttribute(attr, url);
      else node.remove();
    });
    doc.querySelectorAll('a[href]').forEach(node => {
      const value = node.getAttribute('href');
      if (value.startsWith('#')) return;
      const path = value.split(/[?#]/)[0];
      if (node.hasAttribute('data-preview-link')) {
        node.setAttribute('href', '#navigator-preview');
      } else if (Object.hasOwn(routes, path)) {
        node.setAttribute('href', routes[path]);
      } else {
        node.setAttribute('href', '#');
        node.setAttribute('aria-disabled', 'true');
        node.setAttribute('data-demo-unavailable', '');
      }
    });
    doc.querySelectorAll('form').forEach(form => form.removeAttribute('action'));
    doc.querySelectorAll('#global-create-issue, [data-bulk-options] > summary, [data-card-drag], [data-card-move]').forEach(node => {
      node.setAttribute('data-demo-unavailable', '');
      node.setAttribute('aria-disabled', 'true');
    });
    return doc;
  };

  const responses = Object.fromEntries(Object.entries(fragments).map(([path, value]) => [path, scrub(parse(value)).body.innerHTML]));
  const doc = scrub(parse(html));
  doc.body.setAttribute('data-static-demo', '');
  const syncLabel = doc.querySelector('[data-sync-label]');
  const syncDetail = doc.querySelector('[data-sync-detail]');
  if (syncLabel) syncLabel.textContent = 'Demo';
  if (syncDetail) syncDetail.textContent = 'Sample workspace';
  const canvas = doc.querySelector('[data-whiteboard-canvas][data-save]');
  const whiteboardSaves = canvas ? [...canvas.querySelectorAll('[data-whiteboard-object]')].map(node =>
    `${canvas.dataset.save}/${encodeURIComponent(node.dataset.whiteboardObject)}`) : [];

  const csp = doc.createElement('meta');
  csp.httpEquiv = 'Content-Security-Policy';
  csp.content = "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; form-action 'none'; base-uri 'none'";
  doc.head.prepend(csp);
  const css = doc.createElement('link');
  css.rel = 'stylesheet';
  css.href = './snapshot.css';
  doc.head.append(css);

  const payload = doc.createElement('script');
  payload.type = 'application/json';
  payload.id = 'demo-snapshot';
  payload.textContent = JSON.stringify({ fragments: responses, whiteboardSaves }).replaceAll('<', '\\u003c');
  const notice = doc.createElement('p');
  notice.className = 'demo-notice';
  notice.id = 'demo-notice';
  notice.setAttribute('role', 'status');
  notice.hidden = true;
  doc.body.append(payload, notice);

  const runtime = doc.createElement('script');
  runtime.src = './runtime.js';
  runtime.defer = true;
  doc.head.insertBefore(runtime, doc.head.querySelector('script'));
  return '<!doctype html>\n' + doc.documentElement.outerHTML;
}
