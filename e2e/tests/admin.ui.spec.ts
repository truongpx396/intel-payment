import AxeBuilder from '@axe-core/playwright';
import type { Page } from '@playwright/test';
import { randomUUID } from 'node:crypto';
import { resolve } from 'node:path';
import { expect, freshScope, grant, requireUiStack, settle, test as creditsTest, type Scope } from './credits-support';
import { bearer } from './support';
import { startHost, type Host } from './ui-host';

// The operator console (ui/examples/admin-console), in a real Chromium, over a real paymentd and worker: that what it sends is what
// the admin API takes, that a request it calls done was done by the worker, and that the browser never holds the credential. Its
// rules are held by the jsdom tests under ui/. Each test takes its own scope or its own plan code, so they run in parallel.
const PAGE_DIR = resolve(__dirname, '../../ui/examples/admin-console/dist-host');

const test = creditsTest.extend<object, { console_: Host }>({
  console_: [
    async ({}, use) => {
      const host = await startHost({ upstream: process.env.E2E_BASE_URL ?? '', token: process.env.E2E_SERVICE_TOKEN ?? '', dir: PAGE_DIR });
      await use(host);
      await host.close();
    },
    { scope: 'worker' },
  ],
});
test.beforeEach(() => requireUiStack());

const MINUS = '−';
const WCAG = ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa', 'best-practice'];

function trapErrors(page: Page): string[] {
  const errors: string[] = [];
  page.on('console', (m) => m.type() === 'error' && errors.push(m.text()));
  page.on('pageerror', (e) => errors.push(`uncaught: ${e.message}`));
  return errors;
}

const card = (page: Page, name: string) => page.getByRole('region', { name, exact: true });
const section = (page: Page, name: string) => page.getByRole('navigation', { name: 'Sections' }).getByRole('button', { name: new RegExp(`^${name}`) });

async function open(page: Page, host: Host) {
  await page.goto(host.url);
  await page.getByLabel('Your name').fill('e2e-operator');
}

async function lookUp(page: Page, scope: Scope) {
  await page.getByLabel('Scope id').fill(scope.id);
  await page.getByRole('button', { name: 'Look up' }).click();
  await expect(card(page, 'Balance')).toBeVisible();
}

async function review(page: Page, amount: string) {
  const adjust = card(page, 'Adjust the balance');
  await adjust.getByLabel('Amount', { exact: true }).fill(amount);
  await adjust.getByLabel('Reason for the adjustment').fill('e2e: charged twice');
  await adjust.getByRole('button', { name: 'Review adjustment' }).click();
  return adjust;
}

const audit = async (page: Page) => (await new AxeBuilder({ page }).withTags(WCAG).analyze()).violations;

test('an adjustment is recorded, done by the worker, and in the books under the operator who made it', async ({ page, request, console_ }) => {
  const errors = trapErrors(page);
  const scope = freshScope();
  await grant(request, scope, 1_000);
  await settle(request, scope, 1);
  await open(page, console_);
  await lookUp(page, scope);
  await expect(page.getByText('1,000 credits left')).toBeVisible();

  const adjust = await review(page, '-300');
  await expect(adjust.getByRole('group', { name: 'Confirm the adjustment' })).toContainText('about 700 after this');
  await adjust.getByRole('button', { name: 'Confirm adjustment' }).click();
  await expect(adjust.getByText('Done.')).toBeVisible({ timeout: 30_000 });
  await expect(adjust).toContainText('The balance is now 700.');
  await expect(page.getByText('700 credits left')).toBeVisible(); // read again, without a reload

  await settle(request, scope, 2);
  await page.getByRole('button', { name: 'Refresh' }).click();
  const row = page.getByRole('row', { name: /admin_adjustment/ });
  await expect(row).toContainText(`${MINUS}300`);
  await expect(row).toContainText('by e2e-operator');

  await section(page, 'Activity').click();
  await expect(card(page, 'Requests from this page').getByRole('row', { name: /Adjustment/ })).toContainText('succeeded');
  expect(errors).toEqual([]);
});

test('a plan is created with the price that was typed, and taken off sale', async ({ page, request, console_ }) => {
  const errors = trapErrors(page);
  const code = `e2e-${randomUUID().slice(0, 8)}`;
  await open(page, console_);
  await section(page, 'Catalogue').click();
  const form = card(page, 'New plan');
  await form.getByLabel('Code').fill(code);
  await form.getByLabel('Name').fill('E2E pack');
  await form.getByLabel('Kind').selectOption('one_time');
  await form.getByLabel('Credits').fill('100');
  await form.getByLabel('Price').fill('19.99');
  await expect(form).toContainText('Sent as 1999 minor units.');
  await form.getByLabel('Reason').fill('e2e');
  await form.getByRole('button', { name: 'Create plan' }).click();
  await expect(form.getByText('Saved.')).toBeVisible();

  const plans = card(page, 'Plans');
  const row = plans.getByRole('row', { name: new RegExp(code) });
  await expect(row).toContainText('19.99 USD');
  await plans.getByLabel('Reason for this change').fill('e2e: done with it');
  await plans.getByRole('button', { name: `Take ${code} off sale` }).click();
  await expect(row).toContainText('Off sale');

  const stored = await (await request.get(`/v1/admin/plans/${code}`, { headers: bearer() })).json();
  expect(stored).toMatchObject({ code, active: false, credit_allotment: 100, prices: { USD: 1999 } });
  expect(errors).toEqual([]);
});

test('a reconcile is asked for and done, and the run is on the drift report', async ({ page, console_ }) => {
  const errors = trapErrors(page);
  await open(page, console_);
  await section(page, 'Health').click();
  await page.getByLabel('Reason for the operation').fill('e2e');
  const repair = card(page, 'Reconcile and recover');
  await repair.getByLabel('Shard').fill('0');
  await repair.getByLabel('Kind').selectOption('full');
  await repair.getByRole('button', { name: 'Reconcile' }).click();
  await expect(repair.getByText('Done.')).toBeVisible({ timeout: 30_000 });
  const drift = card(page, 'Drift');
  await drift.getByRole('button', { name: 'Refresh' }).click();
  await expect(drift.getByRole('group', { name: 'Reconcile runs' })).toContainText('full');
  expect(errors).toEqual([]);
});

test('the browser never holds the service credential', async ({ page, console_ }) => {
  const token = process.env.E2E_SERVICE_TOKEN ?? '';
  const sent: string[] = [];
  const served: string[] = [];
  page.on('request', (r) => sent.push(JSON.stringify(r.headers()) + r.url() + (r.postData() ?? '')));
  page.on('response', async (r) => served.push(await r.text().catch(() => '')));
  await open(page, console_);
  await lookUp(page, freshScope());
  await section(page, 'Catalogue').click();
  await expect(card(page, 'Provider accounts')).toBeVisible();
  await page.waitForLoadState('networkidle');
  expect(sent.length).toBeGreaterThan(3);
  expect(sent.join('\n')).not.toContain(token);
  expect(sent.join('\n').toLowerCase()).not.toContain('authorization');
  expect(served.join('\n')).not.toContain(token);
});

test('accessibility (axe-core, WCAG 2.2 AA and best practice): every view, light and dark', async ({ page, request, console_ }) => {
  const scope = freshScope();
  await grant(request, scope, 1_000);
  await settle(request, scope, 1);
  await open(page, console_);
  expect(await audit(page), 'empty').toEqual([]);
  for (const scheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await section(page, 'Customer').click();
    await lookUp(page, scope);
    await review(page, '-5000'); // the confirmation and its warning, open
    expect(await audit(page), `customer, ${scheme}`).toEqual([]);
    await section(page, 'Catalogue').click();
    await expect(card(page, 'Plans').getByRole('button', { name: 'Refresh' })).toBeVisible();
    await expect(page.getByText('Reading…')).toHaveCount(0);
    expect(await audit(page), `catalogue, ${scheme}`).toEqual([]);
    await section(page, 'Health').click();
    await expect(page.getByText('Reading…')).toHaveCount(0);
    expect(await audit(page), `health, ${scheme}`).toEqual([]);
    await section(page, 'Activity').click();
    expect(await audit(page), `activity, ${scheme}`).toEqual([]);
  }
});

test('390px: nothing makes the page wider than the screen', async ({ page, request, console_ }) => {
  const scope = freshScope();
  await grant(request, scope, 1_000);
  await settle(request, scope, 1);
  await page.setViewportSize({ width: 390, height: 800 });
  await open(page, console_);
  await lookUp(page, scope);
  const overflow = () => page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
  expect(await overflow(), 'customer').toBeLessThanOrEqual(0);
  for (const name of ['Catalogue', 'Health', 'Activity']) {
    await section(page, name).click();
    await expect(page.getByText('Reading…')).toHaveCount(0);
    expect(await overflow(), name).toBeLessThanOrEqual(0);
  }
});
