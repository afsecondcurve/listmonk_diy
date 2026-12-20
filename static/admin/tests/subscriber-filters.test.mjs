import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import { runInNewContext } from 'node:vm';

function page(filters) {
  const source = readFileSync(new URL('../assets/js/views/subscribers.js', import.meta.url), 'utf8');
  const calls = [];
  const window = { _filters: filters, location: {} };
  const view = runInNewContext(`${source.replace(/^import [^;]+;/gm, '')}\ncomponent()`, {
    window, document: { addEventListener() {} }, lineChart() {}, URLSearchParams,
    i18n: { tc() {} }, urls: { api: '/mail/api' },
    u: { confirm: async () => true, reload() {} },
    api: async (_, url, method, data) => calls.push({ url, method, data }),
  });
  return { view, calls, window };
}

test('未提交的名单筛选不能被误当作跨页操作的范围', async () => {
  const { view, calls, window } = page({ listIDs: ['7'], search: 'Lee', status: 'enabled', subStatus: 'unsubscribed' });
  assert.equal(view.filtersChanged, false);
  view.filterList = '9';
  assert.equal(view.filtersChanged, true);
  view.filterList = '7';
  assert.equal(view.filtersChanged, false);
  await view.onBlocklistSelected(true, [], 50);
  assert.deepEqual([...calls[0].data.list_ids], [7]);
  assert.equal(calls[0].data.subscription_status, 'unsubscribed');
  assert.equal(calls[0].data.subscriber_status, 'enabled');
  view.$refs = { exportDialog: { dataset: { url: '/mail/api/subscribers/export' }, close() {} } };
  view.onExport();
  const params = new URL(window.location.href, 'http://localhost').searchParams;
  assert.deepEqual(params.getAll('list_id'), ['7']);
  assert.equal(params.get('subscription_status'), 'unsubscribed');
  assert.equal(params.get('status'), 'enabled');
  assert.equal(params.get('search'), 'Lee');
});

test('订阅明细保留多名单、关键词和选中范围，待应用筛选不能提交', () => {
  const { view, window } = page({ listIDs: ['2', '9'], search: 'a+b' });
  view.$refs = { exportDialog: { dataset: { url: '/mail/api/subscribers/export' }, close() {}, showModal() {} } };
  view.exportIDs = ['8', '12'];
  view.openExport();
  view.exportFormat = 'subscriptions';
  view.exportTags = true;
  view.filterSearch = 'pending';
  view.onExport();
  assert.equal(window.location.href, undefined);
  view.filterSearch = 'a+b';
  view.onExport();
  const params = new URL(window.location.href, 'http://localhost').searchParams;
  assert.deepEqual(params.getAll('list_id'), ['2', '9']);
  assert.deepEqual(params.getAll('id'), ['8', '12']);
  assert.equal(params.get('format'), 'subscriptions');
  assert.equal(params.get('include_tags'), 'true');
  assert.equal(params.get('search'), 'a+b');
});

test('指定名单时禁止空选回退为全部，多个名单分别传参', () => {
  const { view, window } = page({});
  view.$refs = { exportDialog: { dataset: { url: '/mail/api/subscribers/export' }, close() {} } };
  view.exportFormat = 'subscriptions';
  view.exportSpecific = true;
  view.onExport();
  assert.equal(window.location.href, undefined);
  view.exportLists = [{ id: 3 }, { id: 8 }];
  view.onExport();
  const url = new URL(window.location.href, 'http://localhost');
  assert.equal(url.pathname, '/mail/api/subscribers/export');
  assert.deepEqual(url.searchParams.getAll('list_id'), ['3', '8']);
});
