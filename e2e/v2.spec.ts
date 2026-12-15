import { apiAuthHeader } from './auth';
import { test, expect, Page } from '@playwright/test';

const DEMO = { email: 'demo@zzira.dev', password: 'demo1234' };

async function login(page: Page) {
  await page.goto('/login');
  await page.fill('input[name=email]', DEMO.email);
  await page.fill('input[name=password]', DEMO.password);
  await page.click('button[type=submit]');
  await expect(page).toHaveURL('/');
}

test('V2: JQL search via navigator finds a fresh issue', async ({ page, request }) => {
  const marker = `jqlmarker${Date.now()}`;
  const res = await request.post('/rest/api/3/issue', {
    headers: { Authorization: apiAuthHeader() },
    data: { fields: { project: { key: 'ZZ' }, summary: `issue with ${marker}`, issuetype: { name: 'Task' } } },
  });
  expect(res.status()).toBe(201);
  const key = (await res.json()).key;

  await login(page);
  await page.goto(`/issues/ZZ?jql=${encodeURIComponent(`summary ~ "${marker}" ORDER BY key DESC`)}`);
  await expect(page.locator('.list-toolbar strong')).toHaveText('1 work item', { timeout: 20_000 });
  await expect(page.locator(`a:has-text("${key}")`)).toBeVisible({ timeout: 20_000 });
});

test('V2: malformed JQL surfaces the server error inline', async ({ page }) => {
  await login(page);
  await page.goto(`/issues/ZZ?jql=${encodeURIComponent('bogus = 1')}`);
  await expect(page.getByRole('alert')).toContainText('field does not exist');
});

test('V2: navigator filters, sorts, previews, and remembers visible columns', async ({ page, request }) => {
  const marker = `navigator${Date.now()}`;
  for (const suffix of ['alpha', 'beta']) {
    const created = await request.post('/rest/api/3/issue', {
      headers: { Authorization: apiAuthHeader() },
      data: { fields: { project: { key: 'ZZ' }, summary: `${marker} ${suffix}`, issuetype: { name: 'Task' } } },
    });
    expect(created.status()).toBe(201);
  }

  await login(page);
  await page.goto(`/issues/ZZ?mode=basic&text=${encodeURIComponent(marker)}`);
  await expect(page.locator('[data-navigator-row]')).toHaveCount(2);
  const keys = await page.locator('[data-navigator-row]').evaluateAll((rows) => rows.map((row) => row.getAttribute('data-key')));
  await expect(page.locator('.issue-preview-card')).toHaveAttribute('data-preview-key', keys[0]!);

  await page.locator('[data-navigator]').focus();
  await page.keyboard.press('ArrowDown');
  await expect(page.locator('.issue-preview-card')).toHaveAttribute('data-preview-key', keys[1]!);
  await expect(page.locator('[data-navigator-row]').nth(1).locator('[data-preview-link]')).toHaveAttribute('aria-current', 'true');

  await page.getByText('Columns', { exact: true }).click();
  await page.locator('[data-navigator-column][value="updated"]').uncheck();
  await expect(page.locator('th[data-column="updated"]')).toBeHidden();
  await page.reload();
  await expect(page.locator('th[data-column="updated"]')).toBeHidden();
  await expect(page.locator('.issue-preview-card')).toHaveAttribute('data-preview-key', keys[1]!);
  expect(new URL(page.url()).searchParams.get('selected')).toBe(keys[1]);

  await page.getByRole('link', { name: 'JQL', exact: true }).click();
  await page.getByRole('columnheader', { name: 'Summary' }).getByRole('link').click();
  await expect(page.locator('#jql-query')).toHaveValue(/ORDER BY summary ASC$/);
  await expect(page.getByRole('columnheader', { name: 'Summary' })).toHaveAttribute('aria-sort', 'ascending');

  const filterName = `Navigator filter ${Date.now()}`;
  await page.getByText('Save search', { exact: true }).click();
  await page.fill('#save-filter-name', filterName);
  await page.getByRole('button', { name: 'Save filter' }).click();
  await expect(page).toHaveURL(/filter=flt_/);
  await expect(page.locator('#saved-filter option:checked')).toContainText(filterName);
  await expect(page.locator('[data-navigator-row]')).toHaveCount(2);
});

test('V2: administrator bulk-deletes navigator selections and follows task progress', async ({ page, request }) => {
  const marker = `bulk-delete-${Date.now()}`;
  const created = await request.post('/rest/api/3/issue', {
    headers: { Authorization: apiAuthHeader() },
    data: { fields: { project: { key: 'ZZ' }, summary: marker, issuetype: { name: 'Task' } } },
  });
  expect(created.status()).toBe(201);
  const key = (await created.json()).key;
  await login(page);
  await page.goto(`/issues/ZZ?mode=basic&text=${encodeURIComponent(marker)}`);
  await expect(page.locator('[data-navigator-row]')).toHaveCount(1);
  await page.locator('[data-bulk-issue]').check();
  page.once('dialog', (dialog) => dialog.accept());
  await page.getByRole('button', { name: 'Delete selected' }).click();
  await expect(page).toHaveURL(/\/issues\/ZZ\/bulk\/\d+$/);
  await expect(page.getByRole('heading', { name: 'Bulk delete issues' })).toBeVisible();
  await expect(page.locator('.page-header .lozenge')).toHaveText('COMPLETE', { timeout: 20_000 });
  await expect(page.locator('dt', { hasText: /^Processed$/ }).locator('..')).toContainText('1');

  await page.getByRole('link', { name: 'Return to work items' }).click();
  await page.goto(`/issues/ZZ?mode=basic&text=${encodeURIComponent(marker)}`);
  await expect(page.locator('[data-navigator-row]')).toHaveCount(0);
  const lookup = await request.get(`/rest/api/3/issue/${key}`, { headers: { Authorization: apiAuthHeader() } });
  expect(lookup.status()).toBe(404);
});

test('V2: administrator submits a bulk move from the navigator', async ({ page, request }) => {
  const stamp = Date.now();
  const marker = `bulk-move-${stamp}`;
  const headers = { Authorization: apiAuthHeader() };
  const created = await request.post('/rest/api/3/issue', {
    headers,
    data: { fields: { project: { key: 'ZZ' }, summary: marker, issuetype: { name: 'Task' } } },
  });
  expect(created.status()).toBe(201);
  const { key, id } = await created.json();
  const issue = await (await request.get(`/rest/api/3/issue/${key}`, { headers })).json();
  const me = await (await request.get('/rest/api/3/myself', { headers })).json();
  const destinationKey = `MOVE${String(stamp).slice(-6)}`;
  const destination = await request.post('/rest/api/3/project', { headers, data: {
    key: destinationKey, name: `Bulk move ${stamp}`, projectTypeKey: 'software',
    leadAccountId: me.accountId, assigneeType: 'PROJECT_LEAD',
  } });
  expect(destination.status()).toBe(201);
  const taskType = String(issue.fields.issuetype.id);
  const scheme = await request.post('/rest/api/3/issuetypescheme', { headers, data: {
    name: `Tasks only ${stamp}`, defaultIssueTypeId: taskType, issueTypeIds: [taskType],
  } });
  expect(scheme.status()).toBe(201);
  const association = await request.put('/rest/api/3/issuetypescheme/project', { headers, data: {
    projectId: String((await destination.json()).id), issueTypeSchemeId: String((await scheme.json()).issueTypeSchemeId),
  } });
  expect(association.status()).toBe(204);

  await login(page);
  await page.goto(`/issues/ZZ?mode=basic&text=${encodeURIComponent(marker)}`);
  const actions = page.getByRole('region', { name: 'Bulk actions' });
  await expect(actions).toBeHidden();
  await page.locator('[data-bulk-issue]').check();
  await expect(actions.getByRole('status')).toHaveText('1 selected');
  await actions.getByRole('button', { name: 'Clear selection' }).click();
  await expect(actions).toBeHidden();
  await expect(page.locator('[data-bulk-select-all]')).toBeFocused();
  await page.locator('[data-bulk-issue]').check();
  await page.getByText('Move selected', { exact: true }).click();
  const workType = page.getByRole('combobox', { name: 'Work type', exact: true });
  const parent = page.getByLabel('Parent key', { exact: true });
  const subtask = workType.locator('option[data-subtask]').first();
  await expect(subtask).toBeAttached();
  await workType.selectOption((await subtask.getAttribute('value'))!);
  await expect(parent).toBeVisible();
  await expect(parent).toHaveAttribute('required', '');
  const project = page.getByRole('combobox', { name: 'Destination project', exact: true });
  await project.focus();
  await project.selectOption(destinationKey);
  await expect(workType).toBeFocused();
  await expect(workType.locator('option')).toHaveText(['Task']);
  await expect(parent).toBeHidden();
  page.once('dialog', (dialog) => dialog.accept());
  await page.getByRole('button', { name: 'Start move' }).click();
  await expect(page).toHaveURL(/\/issues\/ZZ\/bulk\/\d+$/);
  await expect(page.locator('.page-header .lozenge')).toHaveText('COMPLETE', { timeout: 20_000 });
  const moved = await request.get(`/rest/api/3/issue/${id}`, { headers });
  expect(moved.status()).toBe(200);
  expect((await moved.json()).key).toMatch(new RegExp(`^${destinationKey}-`));
});

test('V2: administrator discovers and runs a common bulk transition', async ({ page, request }) => {
  const marker = `bulk-transition-${Date.now()}`;
  const created = await request.post('/rest/api/3/issue', {
    headers: { Authorization: apiAuthHeader() },
    data: { fields: { project: { key: 'ZZ' }, summary: marker, issuetype: { name: 'Task' } } },
  });
  expect(created.status()).toBe(201);
  const key = (await created.json()).key;
  const before = await request.get(`/rest/api/3/issue/${key}`, { headers: { Authorization: apiAuthHeader() } });
  expect(before.status()).toBe(200);
  const beforeStatusID = (await before.json()).fields.status.id;

  await login(page);
  await page.goto(`/issues/ZZ?mode=basic&text=${encodeURIComponent(marker)}`);
  await page.locator('[data-bulk-issue]').check();
  await page.getByText('Transition selected', { exact: true }).click();
  const transitionPicker = page.locator('.bulk-move-picker select[name="transition"]');
  expect((await transitionPicker.locator('option').first().textContent())!.trim()).not.toBe('');
  await transitionPicker.selectOption({ index: 0 });
  page.once('dialog', (dialog) => dialog.accept());
  await page.getByRole('button', { name: 'Start transition' }).click();
  await expect(page).toHaveURL(/\/issues\/ZZ\/bulk\/\d+$/);
  await expect(page.locator('.page-header .lozenge')).toHaveText('COMPLETE', { timeout: 20_000 });
  await page.goto(`/browse/${key}`);
  const after = await request.get(`/rest/api/3/issue/${key}`, { headers: { Authorization: apiAuthHeader() } });
  expect(after.status()).toBe(200);
  const afterStatus = (await after.json()).fields.status;
  expect(afterStatus.id).not.toBe(beforeStatusID);
  await expect(page.locator('.issue-details .details-heading .lozenge')).toHaveText(afterStatus.name);
});

test('V2: custom field created via API is fillable in the UI and filterable', async ({ page, request }) => {
  const cfName = `E2E Points ${Date.now()}`;
  const created = await request.post('/rest/api/3/field', {
    headers: { Authorization: apiAuthHeader() },
    data: { name: cfName, type: 'text', description: 'e2e' },
  });
  expect(created.status()).toBe(201);
  const cf = (await created.json()).id;

  const key = await (async () => {
    const res = await request.post('/rest/api/3/issue', {
      headers: { Authorization: apiAuthHeader() },
      data: { fields: { project: { key: 'ZZ' }, summary: `CF issue ${Date.now()}`, issuetype: { name: 'Task' } } },
    });
    return (await res.json()).key;
  })();

  await login(page);
  await page.goto(`/browse/${key}`);
  await page.locator('#edit-issue-button').click();
  await expect(page.locator(`input[name="${cf}"]`)).toBeVisible();
  await page.fill(`input[name="${cf}"]`, '42');
  await page.click('.modal button[type=submit]');
  await expect(page.locator('.issue-view')).toBeVisible({ timeout: 20_000 });

  // filterable via JQL
  await expect.poll(async () => {
    const r = await request.get('/rest/api/3/search', {
      headers: { Authorization: apiAuthHeader() },
      params: { jql: `${cf} = "42"` },
    });
    return (await r.json()).total;
  }, { timeout: 10_000 }).toBe(1);
});
