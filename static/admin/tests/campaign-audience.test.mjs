import assert from 'node:assert/strict';
import { existsSync, readFileSync } from 'node:fs';
import { test } from 'node:test';
import { runInNewContext } from 'node:vm';

// 执行实际组件方法，网络和确认弹框均隔离，不请求真实任务接口。
function page(editor = false) {
  const calls = [];
  const messages = [];
  const context = {
    document: { addEventListener() {} }, config: {}, urls: { api: '/api' }, AbortController,
    ListTag: class { constructor(l) { this.id = l.id; } },
    i18n: { t: (key) => key, ts: (key, params) => ({ key, ...params }) },
    u: {
      confirm: async (msg) => { messages.push(msg); return false; },
      toast: (msg) => messages.push(msg), reload() {}, redirect() {},
      formatNumber: String, niceDate: String, normalizeTags: (tags) => tags,
    },
    api: async (_, url) => { calls.push(url); return { name: 'Saved' }; },
    fetch: async (url) => {
      calls.push(url);
      return { ok: true, json: async () => ({ data: { count: 17, lists: 2, name: 'Saved' } }) };
    },
  };
  const source = (file) => {
    const url = new URL(`../assets/js/${file}.js`, import.meta.url);
    return existsSync(url) ? readFileSync(url, 'utf8').replace(/^import [^;]+;/gm, '').replace(/^export /gm, '') : '';
  };
  const view = runInNewContext(`${source('campaign-audience')}\n${source(editor ? 'views/campaign' : 'views/campaigns')}\ncomponent({ id: 3, lists: [{id: 1}] })`, context);
  view.$store = { admin: { draftGuard: { hasChanges: () => false } } };
  return { view, calls, messages, context };
}

test('列表首次发送从已保存任务重新预估，取消不发起状态请求', async () => {
  const { view, calls, messages } = page();
  await view.onChangeStatus(3, 'Old', 'running', true);
  assert.deepEqual(calls, ['/api/campaigns/3/audience']);
  assert.equal(messages[0].name, 'Saved');
  assert.equal(messages[0].count, '17');
  assert.equal(messages[0].lists, 2);
});

test('恢复不冒充首次发送；人数为零或未知时不修改任务', async () => {
  const { view, calls, messages, context } = page();
  await view.onChangeStatus(3, 'Paused', 'running');
  assert.equal(calls.length, 0);
  assert.equal(messages.pop(), undefined);
  for (const count of [0, null]) {
    context.fetch = async () => ({ ok: true, json: async () => ({ data: { count } }) });
    await view.onChangeStatus(3, 'Draft', 'running', true);
  }
  assert.deepEqual(messages, ['campaigns.audienceEmpty', 'campaigns.audienceError']);
  assert.equal(calls.length, 0);
});

test('切换名单后旧响应不能覆盖新人数，清空时移除预估', async () => {
  const { view, context } = page(true);
  const first = Promise.withResolvers();
  context.fetch = () => first.promise;
  const previous = view.estimateAudience();
  view.form.lists = [{ id: 2 }];
  context.fetch = async () => ({ ok: true, json: async () => ({ data: { count: 5 } }) });
  await view.estimateAudience();
  first.resolve({ ok: true, json: async () => ({ data: { count: 99 } }) });
  await previous;
  assert.equal(view.audienceHint.count, '5');
  view.form.lists = [];
  await view.estimateAudience();
  assert.equal(view.audienceHint, '');
});

test('编辑器确认当前名单和定时时间，必须保存成功才能改状态', async () => {
  const { view, calls, messages, context } = page(true);
  view.form.name = 'Edited';
  view.form.sendLater = true;
  view.form.sendAtLocal = '2030-05-01T10:00';
  context.u.confirm = async (msg) => { messages.push(msg); return true; };
  view.form.headersStr = '[';
  await view.onStart();
  assert.deepEqual(calls, ['/api/campaigns/audience']);
  assert.equal(messages[0].key, 'campaigns.confirmScheduleAudience');
  assert.equal(messages[0].name, 'Edited');
  assert.equal(messages[0].time, view.form.sendAtLocal);
  view.form.headersStr = '[]';
  await view.onStart();
  assert.deepEqual(calls.slice(1), ['/api/campaigns/audience', '/campaigns/3', '/campaigns/3/status']);
});

test('预估期间改为定时发送，不得按旧的立即发送请求继续', async () => {
  const { view, calls, context } = page(true);
  context.u.confirm = async () => true;
  const pending = view.onStart();
  view.form.sendLater = true;
  view.form.sendAtLocal = '2030-05-01T10:00';
  await pending;
  assert.deepEqual(calls, ['/api/campaigns/audience']);
});
