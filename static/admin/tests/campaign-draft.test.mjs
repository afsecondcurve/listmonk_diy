import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import { runInNewContext } from 'node:vm';

// 使用实际 Alpine 组件入口，隔离浏览器与 HTTP，不向后台提交任务。
function page(camp = { id: 1, body: '<p>Hello</p>' }) {
  const window = Object.assign(new EventTarget(), {
    location: { hash: '#tab=content', reload() {} },
    _templates: [{ id: 5, type: 'campaign', is_default: true }],
  });
  const document = Object.assign(new EventTarget(), {
    documentElement: { lang: 'zh-CN' }, body: { hasAttribute: () => false },
  });
  const components = {};
  const stores = {};
  const context = {
    window, document, URLSearchParams, sessionStorage: { getItem() {} }, localStorage: { getItem() {} },
    Alpine: {
      data(name, fn) { components[name] = fn; },
      store(name, value) { return stores[name] ??= value; },
    },
    registerTable() {}, I18n: class { t(key) { return key; } ts(key) { return key; } },
    u: { setI18n() {}, normalizeTags: (tags) => tags, toast() {}, redirect() {} },
    fetch: async () => ({ ok: true, json: async () => ({ data: { id: 1, archive_slug: 'slug' } }) }),
  };
  const source = (file) => readFileSync(new URL(`../assets/js/${file}`, import.meta.url), 'utf8')
    .replace(/^import [^;]+;/gm, '').replace(/^export /gm, '');
  runInNewContext(`${source('main.js')}\n${source('campaign-preview.js')}\n${source('campaign-audience.js')}\n${source('views/campaign.js')}`, context);
  document.dispatchEvent(new Event('alpine:init'));
  const app = Object.assign(components.adminApp(), { $store: stores });
  const view = Object.assign(components.campaignView(camp), {
    $store: stores, $root: new EventTarget(), $nextTick: (fn) => fn(),
    $refs: { previewDialog: { showModal() {}, dataset: { api: "/api/campaigns" } }, previewFrame: { removeAttribute() {} }, previewForm: { submit() {} } },
  });
  view.init();
  const blocked = () => !window.dispatchEvent(new Event('beforeunload', { cancelable: true }));
  return { view, app, window, document, blocked, context };
}

test('正文变更后离开提示，取消后仍保护，撤销到原文不提示', () => {
  const { view, blocked } = page();
  assert.equal(blocked(), false);
  view.form.body += '<p>Draft</p>';
  assert.equal(blocked(), true);
  assert.equal(blocked(), true);
  view.form.body = '<p>Hello</p>';
  assert.equal(blocked(), false);
});

test('点击后台链接先确认，取消不跳转，确认只跳过一次卸载提示', async () => {
  const { view, blocked, context, window, document } = page();
  view.form.body = '未保存正文';
  const target = { href: 'https://example.invalid/admin', target: '', hasAttribute: () => false };
  window.location.href = 'https://example.invalid/admin/campaigns/1';
  let destination = '';
  window.location.assign = (url) => { destination = url; };
  const leave = async (ok) => {
    context.u.confirm = async () => ok;
    const click = new Event('click', { cancelable: true });
    Object.assign(click, { button: 0 });
    document.closest = () => target;
    assert.equal(document.dispatchEvent(click), false);
    await new Promise(resolve => setImmediate(resolve));
  };
  await leave(false);
  assert.equal(destination, '');
  assert.equal(blocked(), true);
  await leave(true);
  assert.equal(destination, target.href);
  assert.equal(blocked(), false);
  assert.equal(blocked(), true);
});

test('校验或请求失败仍保护；只清除实际已保存的改动', async () => {
  const { view, blocked, context } = page();
  view.form.headersStr = '[';
  assert.equal(await view.onSave(), false);
  assert.equal(blocked(), true);
  view.form.headersStr = '[]';
  view.form.subject = 'First';
  const ok = context.fetch;
  context.fetch = async () => { throw new Error('offline'); };
  await assert.rejects(view.onSave(), /offline/);
  assert.equal(blocked(), true);
  context.fetch = ok;
  const pending = view.onSave();
  view.form.subject = 'Next';
  assert.equal(await pending, true);
  assert.equal(blocked(), true);
  view.form.subject = 'First';
  assert.equal(blocked(), false);
  view.onPasteAttachment({ id: 2, filename: 'sample.txt' });
  assert.equal(blocked(), true);
  await view.onSave();
  assert.equal(blocked(), false);
});

test('创建成功的跳转、单独保存归档均不触发确认', async () => {
  const draft = page({});
  draft.view.form.name = 'New';
  assert.equal(draft.blocked(), true);
  draft.context.u.redirect = () => assert.equal(draft.blocked(), false);
  await draft.view.onCreate();
  const archive = page({ id: 3, status: 'finished' });
  archive.view.form.archive = true;
  assert.equal(archive.blocked(), true);
  await archive.view.onSaveArchive();
  assert.equal(archive.blocked(), false);
  archive.view.form.archive = false;
  archive.view.form.body = 'Not submitted to the archive endpoint';
  await archive.view.onSaveArchive();
  assert.equal(archive.blocked(), true);
});

test('切语言取消保留草稿，继续只确认一次，已保存不再提示', async () => {
  const { app, view, window, document, blocked } = page();
  const select = { dataset: { cookiePath: '/admin' } };
  const switchLanguage = () => { select.value = 'en'; app.setLanguage(select); };
  let confirms = 0;
  window.confirm = () => ++confirms > 1;
  window.location.reload = () => assert.equal(blocked(), false);
  view.form.media.push({ id: 8 });
  switchLanguage();
  assert.equal(document.cookie, undefined);
  assert.equal(blocked(), true);
  switchLanguage();
  assert.match(document.cookie, /lm_admin_lang=en/);
  assert.equal(confirms, 2);
  assert.equal(blocked(), true);
  app.hasEdits = true;
  await view.onSave();
  switchLanguage();
  assert.equal(confirms, 2);
});

test('预览、试发地址、可视化编辑器按原始数据重绘均不误报', () => {
  const { view, blocked } = page({ id: 7, content_type: 'visual', body_source: '{ "root": {} }' });
  view.onPreviewContent();
  view.onPreviewArchive();
  view.form.testEmails = ['demo@example.invalid'];
  assert.equal(blocked(), false);
  view.form.body_source = '{"root":{}}';
  view.form.body = '<html>rendered</html>';
  assert.equal(blocked(), false);
  view.form.body_source = '{"root":{"data":{}}}';
  assert.equal(blocked(), true);
  view.destroy();
  assert.equal(blocked(), false);
});

test('跟随浏览器可以固定当前语种，取消时保留原选择，切回自动会清除子路径 Cookie', () => {
  const { app, view, window, document } = page();
  const select = { value: 'zh-CN', dataset: { cookiePath: '/mail/admin', preference: 'auto' } };
  let reloads = 0;
  window.location.reload = () => reloads++;
  view.form.name = 'unsaved';
  window.confirm = () => false;
  app.setLanguage(select);
  assert.equal(select.value, 'auto');
  assert.equal(document.cookie, undefined);
  assert.equal(reloads, 0);

  window.confirm = () => true;
  select.value = 'zh-CN';
  app.setLanguage(select);
  assert.equal(document.cookie, 'lm_admin_lang=zh-CN; Path=/mail/admin; Max-Age=31536000; SameSite=Lax');
  select.dataset.preference = 'zh-CN';
  select.value = 'auto';
  app.setLanguage(select);
  assert.equal(document.cookie, 'lm_admin_lang=; Path=/mail/admin; Max-Age=0; SameSite=Lax');
  assert.equal(reloads, 2);
  assert.equal(view.form.name, 'unsaved');
});
