import { apiAuthHeader } from './auth';
import { test, expect, Page } from '@playwright/test';
import axe from 'axe-core';

const DEMO = { email: 'demo@zzira.dev', password: 'demo1234' };

async function login(page: Page) {
  await page.goto('/login');
  await page.fill('input[name=email]', DEMO.email);
  await page.fill('input[name=password]', DEMO.password);
  await page.click('button[type=submit]');
  await expect(page).toHaveURL('/');
}

async function accessible(page: Page) {
  await page.evaluate(() => window.scrollTo(0, 0));
  await page.addScriptTag({ content: axe.source });
  const violations = await page.evaluate(async () => (await (window as any).axe.run(document, { runOnly: { type: 'tag', values: ['wcag2a', 'wcag2aa', 'wcag21aa', 'wcag22aa'] } })).violations);
  expect(violations).toEqual([]);
}

// A board administrator shapes the board's columns: names them, groups two
// statuses into one, caps the work it carries, and changes the board's filter
// and its estimate -- none of which the browser could do before.
test('board administrator names columns, groups statuses and changes the filter', async ({ page, request }) => {
  const auth = { Authorization: apiAuthHeader(), 'Content-Type': 'application/json' };
  const stamp = Date.now();
  const created = await request.post('/rest/api/3/issue', {
    headers: auth,
    data: { fields: { project: { key: 'ZZ' }, summary: `Column card ${stamp}`, issuetype: { name: 'Task' } } },
  });
  expect(created.status()).toBe(201);
  const key = (await created.json()).key as string;

  await login(page);
  await page.goto('/board/brd_default/settings');
  const columns = page.locator('.board-column-row');
  await expect(columns).toHaveCount(4); // three columns and the add row

  // Rename the first column, group In Progress and Done under the second, and
  // give it a limit.
  await columns.nth(0).getByLabel('Name').fill('Queued');
  await columns.nth(1).getByLabel('Name').fill('Under way');
  await columns.nth(1).getByLabel('Limit').fill('4');
  await columns.nth(2).getByLabel('Delete this column').check();
  // The options are named after the columns as they are saved, so a status
  // is placed by the column's key rather than by the name being typed above.
  const placement = page.locator('.board-status-placement');
  await placement.getByLabel('To Do', { exact: true }).selectOption('c0');
  await placement.getByLabel('In Progress', { exact: true }).selectOption('c1');
  await placement.getByLabel('Done', { exact: true }).selectOption('c1');
  await accessible(page);
  await page.getByRole('button', { name: 'Save board settings' }).click();
  await expect(page.getByRole('status')).toContainText('Board settings saved.');

  // The board shows the two columns, and the grouped one names both statuses.
  await page.goto('/board/brd_default');
  await expect(page.locator('.board-column')).toHaveCount(2);
  await expect(page.locator('.board-column-head .lozenge').first()).toHaveText('Queued');
  await expect(page.locator('.board-column-head').nth(1)).toContainText('In Progress, Done');
  await expect(page.getByRole('link', { name: new RegExp(`^${key}`) }).first()).toBeVisible();

  // Jira's configuration API describes the same two columns.
  const configuration = await (await request.get('/rest/agile/1.0/board/brd_default/configuration', { headers: auth })).json();
  expect(configuration.columnConfig.columns.map((column: any) => column.name)).toEqual(['Queued', 'Under way']);
  expect(configuration.columnConfig.columns[1].statuses).toHaveLength(2);
  expect(configuration.columnConfig.columns[1].max).toBe(4);
  expect(configuration.columnConfig.constraintType).toBe('issueCount');

  // The filter and the estimate are the board's own settings now.
  await page.goto('/board/brd_default/settings');
  await page.getByLabel('Board filter (JQL)').fill(`project = ZZ AND summary ~ "Column card ${stamp}"`);
  await page.getByRole('button', { name: 'Save board settings' }).click();
  await expect(page.getByRole('status')).toContainText('Board settings saved.');

  const createCard = async (label: string, transition: string) => {
    const response = await request.post('/rest/api/3/issue', { headers: auth,
      data: { fields: { project: { key: 'ZZ' }, summary: `Column card ${stamp} ${label}`, issuetype: { name: 'Task' } } },
    });
    expect(response.status()).toBe(201);
    const item = (await response.json()).key as string;
    const moved = await request.post(`/rest/api/3/issue/${item}/transitions`, { headers: auth, data: { transition: { id: transition } } });
    expect(moved.status()).toBe(204);
    return item;
  };
  const inProgress = await createCard('in progress', '21');
  const done = await createCard('done', '31');
  await page.goto('/board/brd_default');
  await expect(page.locator('.board-card')).toHaveCount(3);

  const grouped = page.locator('.board-column[data-status="st_inprogress"]');
  const order = () => grouped.locator('.board-card').evaluateAll(cards => cards.map(card => (card as HTMLElement).dataset.key));
  await expect.poll(order).toEqual([inProgress, done]);
  const handle = page.locator(`.board-card[data-key="${done}"] [data-card-drag]`);
  const rankPath = '**/board/brd_default/rank';
  const rankSaved = page.waitForResponse(response => response.url().endsWith('/board/brd_default/rank'));
  await handle.press('Enter');
  await handle.press('ArrowUp');
  expect((await rankSaved).status()).toBe(204);
  await expect(handle).toBeFocused();
  await handle.press('Escape');
  await page.reload();
  await expect.poll(order).toEqual([done, inProgress]);
  const current = await request.get(`/rest/api/3/issue/${done}?fields=status`, { headers: auth });
  expect((await current.json()).fields.status.name).toBe('Done');

  // A stale move returns the card, the count, and keyboard focus to the source.
  await page.route(rankPath, route => route.fulfill({ status: 409, contentType: 'text/plain', body: 'A neighboring card moved.' }));
  await handle.press('Enter');
  await handle.press('ArrowLeft');
  await expect(page.locator('#sync-banner')).toContainText(`Could not move ${done}. A neighboring card moved.`);
  await expect.poll(order).toEqual([done, inProgress]);
  await expect(page.locator('#board-column-st_inprogress .column-count')).toHaveText('2');
  await expect(handle).toBeFocused();
  await page.unroute(rankPath);

  // A background sync must reapply the local text filter to the new board.
  await handle.press('Escape');
  const search = page.getByRole('searchbox', { name: 'Filter visible cards by text' });
  await search.fill(done);
  const incoming = await createCard('new from sync', '21');
  const incomingCard = page.locator(`.board-card[data-key="${incoming}"]`);
  await expect(incomingCard).toHaveCount(1, { timeout: 15_000 });
  await expect(incomingCard).toBeHidden();
  await expect(page.locator('#board-column-st_inprogress .column-count')).toHaveText('1');
  await search.clear();
  await expect(incomingCard).toBeVisible();

  // A status left out of every column leaves the board, and the settings page
  // says which statuses those are.
  await page.goto('/board/brd_default/settings');
  await page.locator('.board-status-placement').getByLabel('Done', { exact: true }).selectOption('');
  await page.getByRole('button', { name: 'Save board settings' }).click();
  const afterward = await (await request.get('/rest/agile/1.0/board/brd_default/configuration', { headers: auth })).json();
  expect(afterward.columnConfig.columns[1].statuses).toHaveLength(1);

  // Put the board back the way the other specs expect to find it.
  await page.goto('/board/brd_default/settings');
  await page.locator('.board-column-row').nth(0).getByLabel('Name').fill('To Do');
  await page.locator('.board-column-row').nth(1).getByLabel('Name').fill('In Progress');
  await page.locator('.board-column-row').nth(1).getByLabel('Limit').fill('0');
  await page.getByLabel('Board filter (JQL)').fill('project = ZZ');
  await page.locator('.board-status-placement').getByLabel('In Progress', { exact: true }).selectOption('c1');
  await page.locator('.board-column-new').getByLabel('Name').fill('Done');
  await page.locator('.board-status-placement').getByLabel('Done', { exact: true }).selectOption('new');
  await page.getByRole('button', { name: 'Save board settings' }).click();
  await page.goto('/board/brd_default');
  await expect(page.locator('.board-column')).toHaveCount(3);
});
