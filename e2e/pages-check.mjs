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
  await expect(frame.locator('#navigator-preview [data-preview-key]')).toHaveAttribute('data-preview-key', key);

  await page.getByRole('button', { name: 'Next step' }).click();
  await expect(scene).toHaveValue('board');
  const card = frame.locator('[data-issue-preview]').first();
  const cardKey = (await card.getAttribute('data-issue-preview')).split('/')[2];
  await card.click();
  await expect(frame.locator('#board-preview [data-preview-key]')).toHaveAttribute('data-preview-key', cardKey);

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
