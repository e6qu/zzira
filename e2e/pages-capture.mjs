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
  await visit(paths.storefront);
  paths.kanban = await link(page.locator('.nav-board'));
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
    '/projects/WEB': 'storefront.html',
    '/dashboards': 'dashboard.html',
    '/wiki': 'wiki.html',
    [engineering]: 'wiki.html',
  });

  await mkdir(resolve(output, 'demo'), { recursive: true });
  await mkdir(resolve(output, 'screenshots'), { recursive: true });

  const workspace = { projects: {}, previews: {}, editors: {}, create: {} };
  for (const scene of scenes) {
    const html = await visit(paths[scene.id]);
    if (scene.id === 'whiteboard') await page.locator('[data-whiteboard-object]').first().waitFor();
    if (!['wiki', 'kanban', 'storefront', 'types'].includes(scene.id)) {
      await page.screenshot({
        path: resolve(output, 'screenshots', `${scene.id}.jpg`),
        type: 'jpeg', quality: 87, animations: 'disabled',
        style: '#sync-banner { visibility: hidden }',
      });
    }
    const endpoints = await page.locator('[data-preview-url], [data-issue-preview], #dashboard-grid[data-content-url]').evaluateAll(nodes =>
      [...new Set(nodes.map(node => node.dataset.previewUrl || node.dataset.issuePreview || node.dataset.contentUrl))]);
    const fragments = scene.project ? workspace.previews : {};
    for (const endpoint of endpoints.filter(endpoint => !Object.hasOwn(fragments, endpoint))) {
      fragments[endpoint] = await getFragment(endpoint);
    }
    const snapshot = await page.evaluate(renderSnapshot, { html, routes, fragments: scene.project ? {} : fragments, project: scene.project });
    await writeFile(resolve(output, 'demo', `${scene.id}.html`), snapshot);
    if (scene.project) {
      const samples = await page.evaluate(() => ({
        row: document.querySelector('[data-navigator-row]')?.outerHTML,
        card: document.querySelector('.board-card')?.outerHTML,
        boardId: document.body.dataset.board,
        statusIds: Array.from(document.querySelectorAll('.board-column-head'), node => node.dataset.status),
        statusNames: Array.from(document.querySelectorAll('.board-column-head .lozenge-column'), node => node.textContent.trim()),
        work: Boolean(document.querySelector('[data-navigator]')),
      }));
      const config = workspace.projects[scene.project] ??= {};
      if (samples.work) {
        config.row = samples.row;
        config.workPage = `${scene.id}.html`;
      } else {
        config.card = samples.card;
        config.boardId = samples.boardId;
        config.statuses = Object.fromEntries(samples.statusIds.map((id, index) => [id, samples.statusNames[index]]));
      }
    }
    if (scene.id === 'types') {
      workspace.types = await page.locator('[data-work-type-id]').evaluateAll(cards => Object.fromEntries(cards.map(card => [
        card.dataset.workTypeId,
        { name: card.querySelector('h2').textContent.trim(), level: Number(card.querySelector('header p').textContent.split('level ').at(-1)) },
      ])));
    }
    console.log(`Captured ${scene.id} and ${endpoints.length} responses`);
  }

  for (const key of Object.keys(workspace.projects)) {
    const initial = await getFragment(`/issues/new?project=${key}`);
    const types = await page.evaluate(html => {
      const select = new DOMParser().parseFromString(html, 'text/html').querySelector('#create-issuetype');
      return [...select.options].map(option => ({ value: option.value, label: option.label, selected: option.selected }));
    }, initial);
    workspace.create[key] = {};
    workspace.projects[key].defaultType = types.find(type => type.selected)?.value;
    for (const type of types) {
      workspace.create[key][type.value] = {
        label: type.label,
        html: type.selected ? initial : await getFragment(`/issues/new?project=${key}&issuetype=${type.value}`),
      };
    }
  }
  const keys = Object.keys(workspace.previews).map(path => path.split('/')[2]);
  // Keep the number of simultaneous captures within the disposable server's
  // connection budget.
  for (let offset = 0; offset < keys.length; offset += 5) {
    await Promise.all(keys.slice(offset, offset + 5).map(async key => {
      workspace.editors[key] = await getFragment(`/issues/${key}/edit`);
    }));
  }
  const data = await page.evaluate(renderSnapshot, { routes, workspace });
  await writeFile(resolve(output, 'demo', 'workspace.js'), `window.zziraDemoWorkspace = ${JSON.stringify(data).replaceAll('<', '\\u003c')};\n`);

  async function getFragment(path) {
    const response = await page.request.get(path, { headers: { 'HX-Request': 'true' } });
    if (!response.ok()) throw new Error(`Could not capture ${path}: ${response.status()}`);
    return response.text();
  }
} finally {
  await browser.close();
}

// Runs in Chromium so the browser parses the same HTML as a visitor would.
function renderSnapshot({ html, routes, fragments, project, workspace }) {
  const parse = markup => new DOMParser().parseFromString(markup, 'text/html');
  const appScripts = new Set(['/static/app.js', '/static/dashboards.js', '/static/sortable.min.js', '/static/whiteboard.js']);
  const asset = value => /^\/static\/(?:css|img)\/[a-zA-Z0-9_./-]+(?:\?[^#]*)?$/.test(value) && !value.includes('..')
    ? value.replace('/static/', '../assets/app/') : '';
  const scrub = doc => {
    doc.querySelectorAll('base, iframe, object, embed, meta[http-equiv]').forEach(node => node.remove());
    doc.querySelectorAll('script').forEach(node => {
      const src = node.getAttribute('src') || '';
      if (appScripts.has(src.split('?')[0])) node.setAttribute('src', src.replace('/static/', '../assets/app/'));
      else node.remove();
    });
    doc.querySelectorAll('button[hx-get^="/issues/new"]').forEach(node => {
      node.dataset.demoCreate = new URL(node.getAttribute('hx-get'), 'https://demo.invalid').searchParams.get('project') || '';
    });
    doc.querySelectorAll('button[onclick="window.zzira.closeModal()"]').forEach(node => {
      node.dataset.demoClose = '';
    });
    doc.querySelectorAll('form[action="/settings/work-types"]').forEach(form => {
      const action = form.elements.action?.value;
      if (action === 'create' || action === 'update') form.dataset.demoWorkType = action;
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
      } else if (node.closest('.issue-list thead')) {
        const query = new URL(value, 'https://demo.invalid').searchParams;
        node.dataset.demoSort = query.get('sort');
        node.dataset.demoDirection = query.get('direction');
        node.setAttribute('aria-label', `Sort by ${node.textContent.trim()}`);
        node.setAttribute('href', '#navigator-keyboard-help');
      } else if (Object.hasOwn(routes, path)) {
        node.setAttribute('href', routes[path]);
      } else {
        node.setAttribute('href', '#');
        node.setAttribute('aria-disabled', 'true');
        node.setAttribute('data-demo-unavailable', '');
      }
    });
    doc.querySelectorAll('form').forEach(form => form.removeAttribute('action'));
    doc.querySelectorAll('[data-bulk-options] > summary').forEach(node => {
      node.setAttribute('data-demo-unavailable', '');
      node.setAttribute('aria-disabled', 'true');
    });
    return doc;
  };
  const fragment = html => scrub(parse(html)).body.innerHTML;
  if (workspace) {
    for (const config of Object.values(workspace.projects)) {
      const row = scrub(parse(`<table><tbody>${config.row}</tbody></table>`)).querySelector('[data-navigator-row]');
      config.row = row.outerHTML;
      config.card = fragment(config.card);
    }
    for (const path of Object.keys(workspace.previews)) workspace.previews[path] = fragment(workspace.previews[path]);
    for (const key of Object.keys(workspace.editors)) workspace.editors[key] = fragment(workspace.editors[key]);
    for (const types of Object.values(workspace.create)) {
      for (const type of Object.values(types)) type.html = fragment(type.html);
    }
    return workspace;
  }

  const responses = Object.fromEntries(Object.entries(fragments).map(([path, value]) => [path, fragment(value)]));
  const doc = scrub(parse(html));
  doc.body.setAttribute('data-static-demo', '');
  if (project) doc.body.dataset.demoProject = project;
  if (doc.body.matches('.page-work-types')) {
    doc.querySelectorAll('.metadata-delete, .metadata-translations, [aria-labelledby="work-type-scheme-heading"]').forEach(node => node.remove());
    doc.querySelector('.page-header p').textContent = 'New work types are available in Payments and Storefront.';
  }
  if (project) doc.querySelectorAll('.board-quick-filters, .pagination, .list-toolbar strong + .muted').forEach(node => node.remove());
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
  const workspaceScript = doc.createElement('script');
  workspaceScript.src = './workspace.js';
  workspaceScript.defer = true;
  // Every scene has the global Create button.
  doc.head.insertBefore(workspaceScript, runtime);
  const workScript = doc.createElement('script');
  workScript.src = './work.js';
  workScript.defer = true;
  doc.head.insertBefore(workScript, runtime);
  return '<!doctype html>\n' + doc.documentElement.outerHTML;
}
