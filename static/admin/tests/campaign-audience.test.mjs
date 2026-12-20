import assert from 'node:assert/strict';
import { existsSync, readFileSync } from 'node:fs';
import { test } from 'node:test';
import { runInNewContext } from 'node:vm';

// 执行实际组件方法，网络和确认弹框均隔离，不请求真实任务接口。
function page(editor = false, campaign = { id: 3, lists: [{ id: 1 }] }, reply = {}) {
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
  const component = runInNewContext(`${source('campaign-preview')}\n${source('campaign-audience')}\n${source(editor ? 'views/campaign' : 'views/campaigns')}\ncomponent`, context);
  const view = component(campaign, [], reply);
  view.$store = { admin: { draftGuard: { hasChanges: () => false } } };
  return { view, calls, messages, context };
}

const mailboxes = [{ id: 4, email: 'other@example.test' }, { id: 8, email: 'default@example.test', is_default: true }];

test('创建草稿应用个人默认回复地址，未配置则兼容原自定义头', async () => {
  for (const boxes of [mailboxes, []]) {
    const { view, context } = page(true, {}, { mailboxes: boxes });
    const headers = [{ 'Reply-To': 'custom@example.test', 'X-Tag': 'a' }];
    view.form.headersStr = JSON.stringify(headers);
    let payload;
    context.api = async (_, url, method, data) => { payload = data; return { id: 1 }; };
    await view.onCreate();
    assert.equal(payload.reply_mailbox_id, boxes.length ? 8 : undefined);
    assert.equal(view.replyAddress, boxes.length ? 'default@example.test' : 'custom@example.test');
    assert.equal(JSON.stringify(payload.headers), JSON.stringify(boxes.length ? [{ 'X-Tag': 'a' }] : headers));
  }
});

test('已删除地址和旧自定义回复头默认保留，试发不改快照，保存后使用新快照', async () => {
  for (const custom of [false, true]) {
    const old = custom ? 'Team <old@example.test>' : 'old@example.test';
    const { view, context } = page(true, { id: 5, messenger: 'email-2', headers: [{ 'REPLY-to': old, 'X-Tag': 'a' }] },
      { mailboxes, saved: custom ? '' : old, custom });
    const payloads = [];
    context.api = async (_, url, method, data) => {
      payloads.push(data);
      return { headers: data.reply_mailbox_id === 4 ? [{ 'Reply-To': mailboxes[0].email }] : [] };
    };
    assert.equal(view.replyAddress, old);
    assert.deepEqual(JSON.parse(view.form.headersStr), [{ 'X-Tag': 'a' }]);
    await view.onTest();
    view.form.reply_mailbox_id = 4;
    await view.onTest();
    view.form.reply_mailbox_id = -1;
    assert.equal(view.replyAddress, old);
    view.form.reply_mailbox_id = 4;
    await view.onSave();
    assert.equal(view.replyAddress, mailboxes[0].email);
    await view.onTest();
    view.form.reply_mailbox_id = 0;
    await view.onSave();
    assert.equal(view.replyAddress, 'campaigns.replyChannel');
    assert.deepEqual(payloads.map((p) => p.reply_mailbox_id), [-1, 4, 4, -1, 0]);
  }
});

test('无个人地址时清除快照，冲突头不得在下次保存时复活', async () => {
  const { view, context } = page(true, { id: 2 }, { saved: 'old@example.test' });
  const payloads = [];
  context.api = async (_, url, method, data) => { payloads.push(data); return { headers: [] }; };
  view.form.headersStr = '[{"Reply-To":"conflict@example.test", "X-Tag":"a"}]';
  view.form.reply_mailbox_id = 0;
  await view.onSave();
  await view.onTest();
  assert.equal(view.replyAddress, 'campaigns.replyChannel');
  assert.deepEqual(JSON.parse(JSON.stringify(payloads[1].headers)), [{ 'X-Tag': 'a' }]);
});

test('已有无回复头的任务不套用新默认；切换 webhook 后不提交个人地址', async () => {
  const { view, context } = page(true, { id: 2 }, { mailboxes });
  const payloads = [];
  context.api = async (_, url, method, data) => { payloads.push(data); return {}; };
  await view.onTest();
  assert.equal(payloads[0].reply_mailbox_id, 0);
  view.form.reply_mailbox_id = 4;
  view.form.messenger = 'webhook';
  await view.onTest();
  assert.equal(payloads[1].reply_mailbox_id, undefined);
  assert.equal(view.replyAddress, undefined);
});

test('复制不携带原回复头，仅邮件通道请求复制者默认地址', async () => {
  for (const messenger of ['email', 'email-2', 'webhook']) {
    const { view, context } = page();
    context.window = { prompt: () => 'copy' };
    let payload;
    context.api = async (_, url, method, data) => {
      if (!data) return { messenger, headers: [{ 'reply-to': 'old@example.test', 'X-Tag': 'a' }, { 'Reply-To': 'second@example.test' }] };
      payload = data;
      return { id: 2 };
    };
    await view.onClone(1, 'source');
    assert.equal(payload.reply_mailbox_id, messenger === 'webhook' ? undefined : -2);
    assert.deepEqual(JSON.parse(JSON.stringify(payload.headers)), [{ 'X-Tag': 'a' }]);
  }
});

test('列表首次确认显示已保存回复地址，编辑页显示当前选择', async () => {
  for (const editor of [true, false]) {
    const { view, messages, context } = page(editor, { id: 3, lists: [{ id: 1 }] }, { mailboxes });
    context.i18n.ts = (key) => key;
    context.fetch = async () => ({ ok: true, json: async () => ({ data: { count: 1, reply_to: 'saved@example.test' } }) });
    if (editor) {
      view.form.reply_mailbox_id = 4;
      await view.onStart();
    } else await view.onChangeStatus(3, 'Name', 'running', true);
    assert.ok(messages[0].includes(editor ? 'other@example.test' : 'saved@example.test'));
  }
});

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
  context.i18n.ts = (key, params) => `${key} ${params.name} ${params.time}`;
  context.u.confirm = async (msg) => { messages.push(msg); return true; };
  view.form.headersStr = '[';
  await view.onStart();
  assert.deepEqual(calls, ['/api/campaigns/audience']);
  assert.ok(messages[0].startsWith(`campaigns.confirmScheduleAudience Edited ${view.form.sendAtLocal}`));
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
