import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { runInNewContext } from 'node:vm';

const src = readFileSync(new URL('../assets/js/views/reply-mailboxes.js', import.meta.url), 'utf8');
const boxes = [{ id: 5, email: 'one@example.test' }, { id: 8, email: 'two@example.test' }];
const imapUrl = '/prefix/admin/user/reply-imap';
const saved = { mailbox_id: 8, host: 'imap.example.test', enabled: true, last_sync: null, last_error: '' };

async function setup({ allowed = true, rows = [saved], confirm = true } = {}) {
  const calls = [];
  const prompts = [];
  const responses = [{ data: boxes }, { data: rows }];
  const view = runInNewContext(`${src.replace(/^import [^;]+;/gm, '')}\nreplyMailboxes('/boxes', 'delete', imapUrl)`, {
    imapUrl: allowed ? imapUrl : undefined,
    document: { addEventListener() {} }, i18n: { t: key => key }, niceDate: value => value,
    window: { confirm(text) { prompts.push(text); return confirm; } },
    async fetch(url, options) {
      calls.push({ url, ...options });
      const body = responses.shift();
      return { ok: !!body?.data, json: async () => body };
    },
  });
  await view.init();
  return { view, calls, prompts, responses };
}

test('无回复权限时仍可管理个人地址，但不请求 IMAP', async () => {
  const { view, calls } = await setup({ allowed: false });
  assert.equal(view.ready, true);
  assert.equal(view.boxes.length, 2);
  assert.equal(calls.length, 1);
});

test('按本人地址 ID 匹配配置，新地址默认关闭，测试不保存且立即擦除授权码', async () => {
  const { view, calls, responses } = await setup();
  assert.equal(calls[1]?.url, imapUrl);
  view.toggleIMAP(boxes[1]);
  assert.equal(view.host, saved.host);
  view.toggleIMAP(boxes[0]);
  assert.equal(view.host, '');
  view.host = ' imap.example.test ';
  const input = { value: 'synthetic' };
  responses.push({ data: { message: 'tested' } });
  const pending = view.runIMAP('test', boxes[0], input);
  assert.equal(input.value, '');
  await pending;
  assert.equal(calls.length, 3);
  assert.equal(calls[2].headers['X-Reply-IMAP'], '1');
  assert.equal(calls[2].redirect, 'error');
  assert.equal(calls[2].mode, 'same-origin');
  assert.deepEqual(JSON.parse(calls[2].body), { action: 'test', mailbox_id: 5, host: saved.host, password: 'synthetic' });
  assert.equal(view.imapMessage, 'tested');
  assert.ok(!view.configs[5]?.enabled);
});

test('同域名允许留空复用，切换域名必须重填，保存后刷新状态', async () => {
  const { view, calls, responses } = await setup({ rows: [{ ...saved, enabled: false }] });
  view.toggleIMAP(boxes[1]);
  view.host = 'new.example.test';
  await view.runIMAP('save', boxes[1], { value: '' });
  assert.equal(calls.length, 2);
  assert.ok(view.imapError);
  view.host = saved.host;
  responses.push({ data: { message: 'saved' } }, { data: [saved] });
  await view.runIMAP('save', boxes[1], { value: '' });
  assert.equal(JSON.parse(calls[2].body).password, '');
  assert.equal(view.configs[8].enabled, true);
});

test('立即同步失败也刷新状态，非凭据操作不提交草稿', async () => {
  const { view, calls, responses } = await setup();
  view.toggleIMAP(boxes[1]);
  responses.push({ message: 'failed' }, { data: [{ ...saved, last_error: 'sync_failed' }] });
  const input = { value: 'unused' };
  await view.runIMAP('sync', boxes[1], input);
  assert.equal(view.imapError, 'failed');
  assert.equal(view.configs[8].last_error, 'sync_failed');
  assert.equal(input.value, '');
  assert.deepEqual(JSON.parse(calls[2].body), { action: 'sync', mailbox_id: 8 });
});

test('禁用后不可同步，清除需确认且不删除地址', async () => {
  const { view, calls, responses, prompts } = await setup();
  view.toggleIMAP(boxes[1]);
  const input = { value: '' };
  responses.push({ data: { message: 'disabled' } }, { data: [{ ...saved, enabled: false }] });
  await view.runIMAP('disable', boxes[1], input);
  await view.runIMAP('sync', boxes[1], input);
  assert.equal(calls.length, 4);
  responses.push({ data: { message: 'cleared' } }, { data: [] });
  await view.runIMAP('clear', boxes[1], input);
  assert.ok(prompts[0].includes(boxes[1].email));
  assert.equal(view.host, '');
  assert.equal(view.boxes.length, 2);
});

test('读取配置失败不阻塞原地址功能，不将未知状态当作已关闭', async () => {
  const { view } = await setup({ rows: null });
  assert.equal(view.ready, true);
  assert.equal(view.configs, null);
});

test('取消清除、错误地址或未知动作均不写入', async () => {
  const { view, calls } = await setup({ confirm: false });
  view.toggleIMAP(boxes[1]);
  const input = { value: '' };
  await view.runIMAP('clear', boxes[1], input);
  await view.runIMAP('save', boxes[0], input);
  await view.runIMAP(undefined, boxes[1], input);
  assert.equal(calls.length, 2);
});
