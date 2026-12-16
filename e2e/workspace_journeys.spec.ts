import { expect, test, type Page } from '@playwright/test';
import { apiAuthHeader } from './auth';

let key: string;
let summary: string;

test.beforeAll(async ({ request }) => {
  const headers = { Authorization: apiAuthHeader() };
  const me = await request.get('/rest/api/3/myself', { headers });
  expect(me.ok()).toBe(true);
  summary = `Workspace journey ${Date.now()}`;
  const created = await request.post('/rest/api/3/issue', {
    headers,
    data: { fields: {
      project: { key: 'ZZ' }, summary, issuetype: { name: 'Task' },
      assignee: { accountId: (await me.json()).accountId },
    } },
  });
  expect(created.status()).toBe(201);
  key = (await created.json()).key;
});

test.afterAll(async ({ request }) => {
  if (!key) return;
  expect((await request.delete(`/rest/api/3/issue/${key}`, {
    headers: { Authorization: apiAuthHeader() },
  })).status()).toBe(204);
});

async function login(page: Page) {
  await page.goto('/login');
  await page.getByLabel('Email').fill('demo@zzira.dev');
  await page.getByLabel('Password', { exact: true }).fill('demo1234');
  await page.getByRole('button', { name: 'Log in', exact: true }).click();
  await expect(page).toHaveURL('/');
}

test('sign-in, assigned work, and project search avoid replica downloads', async ({ page }) => {
  const replicaRequests: string[] = [];
  page.on('request', request => {
    const url = new URL(request.url());
    if (/\/(?:[^/]+\.wasm|wasm_exec\.js|worker\.js)$/.test(url.pathname)) replicaRequests.push(url.pathname);
  });
  await login(page);
  const queue = page.getByRole('region', { name: 'Assigned to me' });
  await expect(queue.getByRole('link', { name: new RegExp(summary) })).toHaveAttribute('href', `/browse/${key}`);

  const switcher = page.locator('.project-switcher');
  await switcher.locator('summary').click();
  const filter = switcher.getByRole('searchbox', { name: 'Filter projects' });
  await filter.fill('no project has this name');
  await expect(switcher.getByRole('status')).toHaveText('No matching projects.');
  await filter.fill('zzira demo');
  await filter.press('Enter');
  const project = switcher.getByRole('link', { name: /ZZIRA Demo/ });
  await expect(project).toBeFocused();
  await project.press('Enter');
  await expect(page).toHaveURL('/projects/ZZ');

  await page.keyboard.press('/');
  const search = page.getByRole('searchbox', { name: 'Search work in ZZ' });
  await expect(search).toBeFocused();
  await search.fill(key.toLowerCase());
  await search.press('Enter');
  await expect(page.locator(`[data-navigator-row][data-key="${key}"]`)).toHaveCount(1);
  expect(replicaRequests).toEqual([]);
});

test('mobile search brings the selected preview into view and returns focus', async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 740 });
  await login(page);
  await page.getByRole('button', { name: 'Expand sidebar', exact: true }).click();
  const switcher = page.locator('.project-switcher');
  await switcher.locator('summary').click();
  await switcher.getByRole('searchbox', { name: 'Filter projects' }).fill('zzira demo');
  await switcher.getByRole('link', { name: /ZZIRA Demo/ }).click();
  await expect(page).toHaveURL('/projects/ZZ');
  const search = page.getByRole('searchbox', { name: 'Search work in ZZ' });
  await search.fill(summary);
  await page.getByRole('button', { name: 'Run work search', exact: true }).click();
  const result = page.locator(`[data-navigator-row][data-key="${key}"] [data-preview-link]`);
  await result.click();
  const preview = page.getByRole('complementary', { name: 'Issue preview' });
  await expect(preview).toBeFocused();
  await expect(preview.getByRole('link', { name: 'Open issue' })).toBeInViewport();
  await preview.getByRole('button', { name: 'Back to results' }).click();
  await expect(result).toBeFocused();
  await result.press('Enter');
  await page.keyboard.press('Escape');
  await expect(result).toBeFocused();
});

test('bulk edit fetches options on demand and can retry a failed load', async ({ page }) => {
  await login(page);
  let requests = 0;
  await page.route('**/issues/ZZ/bulk/options/edit', route => {
    requests++;
    expect(new URLSearchParams(route.request().postData() ?? '').getAll('issue')).toHaveLength(1);
    return requests === 1 ? route.fulfill({ status: 503 }) : route.continue();
  });
  await page.goto(`/issues/ZZ?text=${encodeURIComponent(summary)}`);
  expect(requests).toBe(0);
  await page.getByRole('checkbox', { name: `Select ${key}`, exact: true }).check();
  const editor = page.locator('.bulk-edit-picker');
  await editor.getByText('Edit selected', { exact: true }).click();
  await expect(editor.getByRole('status')).toHaveText('Could not load options.');
  await editor.getByRole('button', { name: 'Retry' }).click();
  await expect(editor.getByRole('button', { name: 'Start edit' })).toBeVisible();
  expect(requests).toBe(2);
});
