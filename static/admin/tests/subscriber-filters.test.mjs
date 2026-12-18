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
  await view.onExport(true, [], 50);
  const params = new URL(window.location.href, 'http://localhost').searchParams;
  assert.deepEqual(params.getAll('list_id'), ['7']);
  assert.equal(params.get('subscription_status'), 'unsubscribed');
  assert.equal(params.get('status'), 'enabled');
  assert.equal(params.get('search'), 'Lee');
});
