import { chromium } from 'playwright';
import { expect } from '@playwright/test';

const browser = await chromium.launch();
const baseURL = process.argv[2] || 'http://localhost:4173/zzira/';
const origin = new URL(baseURL).origin;
try {
  const page = await browser.newPage({ baseURL, viewport: { width: 1440, height: 900 } });
  page.setDefaultTimeout(10000);
  const errors = [];
  page.on('pageerror', error => errors.push(error.message));
  await page.goto('./');
  await expect(page.getByRole('heading', { name: /Work, service/ })).toBeVisible();
  for (const img of await page.locator('img[src*="screenshots"]').all()) {
    await img.scrollIntoViewIfNeeded();
    await expect.poll(() => img.evaluate(node => node.naturalWidth)).toBeGreaterThan(0);
  }

  await page.getByRole('link', { name: 'Compare', exact: true }).click();
  await expect(page.getByRole('table')).toHaveCount(4);
  await page.setViewportSize({ width: 360, height: 780 });
  await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(360);
  await page.setViewportSize({ width: 1440, height: 900 });

  await page.getByRole('link', { name: 'Storybook', exact: true }).click();
  await expect(page.getByRole('button', { name: /Foundations/ })).toBeVisible();
  await page.goto('./storybook/iframe.html?id=components-workspace--buttons&viewMode=story');
  const storyButton = page.getByRole('button', { name: 'Create work item' });
  await expect(storyButton).toBeVisible();
  await expect(storyButton).toHaveCSS('background-color', 'rgb(23, 105, 224)');

  const unexpected = [];
  page.on('request', request => {
    const url = new URL(request.url());
    if (url.protocol.startsWith('http') && (url.origin !== origin || !url.pathname.startsWith(new URL(baseURL).pathname))) {
      unexpected.push(url.pathname);
    }
  });
  await page.goto('./demo/');
  const scene = page.getByLabel('Demo step');
  const frame = page.frameLocator('#workspace');
  for (const [width, height] of [[320, 568], [1440, 900]]) {
    await page.setViewportSize({ width, height });
    const workspace = await page.locator('#workspace').boundingBox();
    const header = await frame.locator('.global-header').boundingBox();
    expect(workspace.y).toBeLessThanOrEqual(48);
    expect(workspace.y + workspace.height).toBeCloseTo(height, 0);
    expect(header.height).toBeLessThanOrEqual(48);
    await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth)).toBe(width);
  }
  await page.getByRole('button', { name: 'Demo help', exact: true }).click();
  const help = page.getByRole('region', { name: 'Demo guide' });
  await expect(help).toContainText('Select a work item');
  await expect(help.getByRole('link', { name: 'Storybook' })).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(help).toBeHidden();

  const rows = frame.locator('[data-navigator-row]');
  const issue = rows.nth(1);
  const key = await issue.getAttribute('data-key');
  await issue.locator('[data-preview-link]').click();
  const navigatorPreview = frame.locator('#navigator-preview [data-preview-key]');
  await expect(navigatorPreview).toHaveAttribute('data-preview-key', key);
  await navigatorPreview.getByRole('button', { name: 'Edit issue' }).click();
  const editor = frame.getByRole('dialog', { name: 'Edit issue' });
  await editor.getByLabel('Summary').fill('Review checkout payment failures');
  await editor.getByLabel('Description').fill('Compare failed payment attempts by issuer.');
  await editor.getByRole('button', { name: 'Save changes' }).click();
  await expect(navigatorPreview.getByRole('heading', { name: 'Review checkout payment failures' })).toBeVisible();
  await expect(issue).toContainText('Review checkout payment failures');

  await page.getByRole('button', { name: 'Next step' }).click();
  await expect(scene).toHaveValue('board');
  const card = frame.locator('[data-issue-preview]').first();
  const cardKey = (await card.getAttribute('data-issue-preview')).split('/')[2];
  await card.click();
  await expect(frame.locator('#board-preview [data-preview-key]')).toHaveAttribute('data-preview-key', cardKey);

  await scene.selectOption('kanban');
  await expect(frame.getByRole('heading', { name: 'Storefront board', exact: true })).toBeVisible();
  await expect(frame.locator('.board-page-header')).toContainText('kanban board');
  await frame.locator('main').getByRole('button', { name: 'Create issue', exact: true }).click();
  const create = frame.getByRole('dialog', { name: 'Create issue' });
  await expect(create.getByLabel('Project')).toHaveValue('WEB');
  await create.getByLabel('Summary').fill('Check receipt delivery');
  await create.getByLabel('Issue type').selectOption({ label: 'Bug' });
  await expect(create.getByLabel('Summary')).toHaveValue('Check receipt delivery');
  await create.getByLabel('Description').fill('Send a receipt after the payment settles.');
  await create.getByText('More fields', { exact: true }).click();
  await create.getByLabel('Assignee', { exact: true }).selectOption({ label: 'Maya Oduya' });
  await create.getByRole('button', { name: 'Create issue', exact: true }).click();
  await expect(create).toBeHidden();
  const createdCard = frame.locator('.board-card').filter({ hasText: 'Check receipt delivery' });
  const createdKey = await createdCard.getAttribute('data-key');
  await expect(createdCard.getByRole('img', { name: 'Bug' })).toBeVisible();
  await expect(createdCard.getByRole('img', { name: 'Assigned to Maya Oduya' })).toBeVisible();
  const boardPreview = frame.locator('#board-preview [data-preview-key]');
  await expect(boardPreview).toHaveAttribute('data-preview-key', createdKey);
  await createdCard.getByLabel(`Move ${createdKey} without dragging`).click();
  await createdCard.getByRole('button', { name: 'Move to next status' }).click();
  await expect(frame.locator('.board-column[data-status="st_inprogress"]').locator(createdCard)).toHaveCount(1);
  await expect(boardPreview).toContainText('In Progress');
  const moveHandle = createdCard.locator('[data-card-drag]');
  await moveHandle.press('Enter');
  await moveHandle.press('ArrowRight');
  await moveHandle.press('Enter');
  await expect(frame.locator('.board-column[data-status="st_done"]').locator(createdCard)).toHaveCount(1);
  await expect(boardPreview).toContainText('Done');
  await moveHandle.dragTo(frame.locator('.board-column[data-status="st_inprogress"] [data-column]'), {
    targetPosition: { x: 18, y: 30 },
  });
  await expect(frame.locator('.board-column[data-status="st_inprogress"]').locator(createdCard)).toHaveCount(1);
  await expect(boardPreview).toContainText('In Progress');

  await frame.getByRole('link', { name: 'Work items', exact: true }).last().click();
  await expect(scene).toHaveValue('storefront');
  const createdRow = frame.locator(`[data-navigator-row][data-key="${createdKey}"]`);
  await expect(createdRow).toContainText('In Progress');
  await createdRow.getByRole('link', { name: 'Check receipt delivery' }).click();
  await expect(navigatorPreview).toContainText('Send a receipt after the payment settles.');
  await page.reload();
  await expect(createdRow).toContainText('Check receipt delivery');
  await expect(createdRow).toContainText('In Progress');
  await expect(navigatorPreview).toHaveAttribute('data-preview-key', createdKey);
  const sortKey = frame.locator('[data-demo-sort="key"]');
  await expect(sortKey).toHaveAccessibleName('Sort by Key');
  await sortKey.click();
  const order = await rows.evaluateAll(items => items.map(row => Number(row.dataset.key.split('-').at(-1))));
  const ascending = [...order].sort((a, b) => a - b);
  expect(order).toEqual(ascending);
  await sortKey.click();
  await expect.poll(() => rows.evaluateAll(items => items.map(row => Number(row.dataset.key.split('-').at(-1))))).toEqual([...order].reverse());
  await expect(navigatorPreview).toHaveAttribute('data-preview-key', createdKey);
  const search = frame.getByRole('region', { name: 'Search work' });
  await search.getByLabel('Contains text').fill('Check receipt delivery');
  await search.getByRole('button', { name: 'Search', exact: true }).click();
  await expect(frame.locator('[data-navigator-row]:visible')).toHaveCount(1);
  await search.getByLabel('Contains text').fill('Nothing in this workspace matches this');
  await search.getByRole('button', { name: 'Search', exact: true }).click();
  await expect(frame.getByText('No work matches. Clear a filter or broaden the query.')).toBeVisible();
  await expect(navigatorPreview).toHaveCount(0);
  await scene.selectOption('kanban');
  await expect(frame.locator('.board-column[data-status="st_inprogress"]').locator(createdCard)).toHaveCount(1);

  await scene.selectOption('types');
  const newType = frame.getByRole('region', { name: 'Create work type' });
  await newType.getByLabel('Name', { exact: true }).fill('Spike');
  await newType.getByRole('button', { name: 'Create work type' }).click();
  const typeCard = frame.locator('[data-work-type-id]').filter({ has: frame.getByRole('heading', { name: 'Spike', exact: true }) });
  await typeCard.getByLabel('Name', { exact: true }).fill('Research spike');
  await typeCard.getByRole('button', { name: 'Save work type' }).click();
  await expect(frame.getByRole('heading', { name: 'Research spike', exact: true })).toBeVisible();
  await scene.selectOption('kanban');
  await page.setViewportSize({ width: 360, height: 760 });
  await frame.locator('main').getByRole('button', { name: 'Create issue', exact: true }).click();
  const dialogBox = await create.boundingBox();
  expect(dialogBox.x).toBeGreaterThanOrEqual(0);
  expect(dialogBox.x + dialogBox.width).toBeLessThanOrEqual(360);
  await expect(create.getByRole('button', { name: 'Create issue', exact: true })).toBeInViewport({ ratio: 1 });
  await create.getByLabel('Issue type').selectOption({ label: 'Research spike' });
  await create.getByLabel('Summary').fill('Compare payment confirmation layouts');
  await create.getByRole('button', { name: 'Create issue', exact: true }).click();
  await expect(frame.locator('.board-card').filter({ hasText: 'Compare payment confirmation layouts' })
    .getByRole('img', { name: 'Research spike' })).toBeVisible();
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.getByRole('button', { name: 'Reset', exact: true }).click();
  await expect(createdCard).toHaveCount(0);
  await scene.selectOption('types');
  await expect(frame.getByRole('heading', { name: 'Research spike', exact: true })).toHaveCount(0);

  await scene.selectOption('dashboard');
  await frame.getByRole('button', { name: 'Refresh', exact: true }).click();
  await expect(frame.locator('#dashboard-refresh-status')).toHaveText('Updated just now.');

  await scene.selectOption('wiki');
  await expect(frame.getByRole('heading', { name: 'Engineering handbook', level: 1 })).toBeVisible();

  await scene.selectOption('whiteboard');
  const note = frame.locator('[data-whiteboard-object]').first();
  const start = Number(await note.getAttribute('data-x'));
  await frame.getByRole('button', { name: 'Zoom in' }).click();
  await expect(frame.locator('[data-whiteboard-zoom]')).toHaveText('125%');
  await note.press('ArrowRight');
  await expect(note).toHaveAttribute('data-x', String(start + 1));
  await expect(frame.locator('[data-whiteboard-status]')).toContainText('moved');
  await page.getByRole('button', { name: 'Reset', exact: true }).click();
  await expect(note).toHaveAttribute('data-x', String(start));

  await scene.selectOption('service');
  await expect(frame.getByRole('heading', { name: 'Service portals' })).toBeVisible();
  expect(unexpected).toEqual([]);
  expect(errors).toEqual([]);

  const noScript = await browser.newPage({ baseURL, javaScriptEnabled: false, viewport: { width: 320, height: 568 } });
  await noScript.goto('./demo/');
  await expect(noScript.getByRole('link', { name: 'See screenshots' })).toBeInViewport();
  await noScript.close();
  console.log('Presentation, comparison, Storybook and static demo passed under /zzira/.');
} finally {
  await browser.close();
}
