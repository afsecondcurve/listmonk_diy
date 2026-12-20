import assert from 'node:assert/strict';
import { readFileSync, readdirSync } from 'node:fs';
import { test } from 'node:test';
import { runInNewContext } from 'node:vm';

function load(name, exports, context = {}) {
  const source = readFileSync(new URL('../assets/js/' + name + '.js', import.meta.url), 'utf8')
    .replace(/^import [^;]+;/gm, '').replace(/^export /gm, '');
  return runInNewContext(source + '\n' + exports, context);
}

test('预览使用未保存的主题、发件人和正文，过期响应与关闭后的响应不能覆盖最新联系人', async () => {
  const pending = [];
  const campaignPreview = load('campaign-preview', 'campaignPreview', {
    AbortController, URLSearchParams,
    fetch: (url, options) => new Promise((resolve) => pending.push({
      url, ...options, done: (subject) => resolve({ ok: true, json: async () => ({ data: { subject, body: subject } }) }),
    })),
  });
  const frame = { removeAttribute(k) { delete this[k]; } };
  const view = Object.assign(campaignPreview(), {
    form: { id: 1, name: 'Draft', subject: 'New', from_email: 'A', body: 'Edited', lists: [{ id: 7 }] },
    $refs: { previewDialog: { dataset: { api: '/mail/api/campaigns' }, showModal() {}, open: true }, previewFrame: frame },
  });
  view.onPreviewContent();
  const p = view.preview;
  p.mode = 'subscriber';
  p.results = [{ id: 3 }, { id: 4 }];
  p.index = 0;
  const old = view.renderPreview();
  p.index = 1;
  const current = view.renderPreview();
  assert.equal(pending[1].signal.aborted, true);
  assert.equal(pending[2].url, '/mail/api/campaigns/1/preview');
  for (const [key, value] of Object.entries({ subscriber_id: '4', list_ids: '[7]', body: 'Edited', subject: 'New', from_email: 'A' })) {
    assert.equal(pending[2].body.get(key), value);
  }
  pending[2].done('latest');
  await current;
  pending[1].done('stale');
  await old;
  assert.equal(frame.srcdoc, 'latest');
  const late = view.renderPreview();
  view.onPreviewClose();
  pending[3].done('closed');
  await late;
  assert.equal(frame.srcdoc, undefined);
  assert.equal(view.preview.results.length, 0);
  assert.equal(view.form.body, 'Edited');
});

test('源码对比保留原始文本，长模板仅对比不同范围', () => {
  const diff = load('template-versions', 'versionDiff');
  assert.equal(diff('x', 'x').length, 0);
  const old = '<script>old</script>';
  const chunks = diff('a\n' + old + '\nb', 'a\nnew\nb');
  assert.deepEqual(Array.from(chunks, (c) => c.kind), ['same', 'removed', 'added', 'same']);
  assert.equal(chunks[1].text, old);
  const prefix = 'row\n'.repeat(1000);
  assert.deepEqual(Array.from(diff(prefix + 'v1', prefix + 'v2'), (c) => c.kind), ['same', 'removed', 'added']);
});

test('可视化编辑器标签、历史和预览字典均注册到中英文后台', () => {
  const file = (p) => readFileSync(new URL(p, import.meta.url), 'utf8');
  const en = JSON.parse(file('../../../i18n/en.json'));
  const zh = JSON.parse(file('../../../i18n/zh-CN.json'));
  const keys = new Set(file('../i18n.txt').split('\n'));
  const dir = new URL('../assets/js/email-builder/src/', import.meta.url);
  const required = new Set(['builder.title']);
  for (const f of readdirSync(dir, { recursive: true })) {
    if (!/\.tsx?$/.test(f)) continue;
    const source = readFileSync(new URL(f, dir), 'utf8');
    for (const m of source.matchAll(/\bt\('([\w]+)'\)|^    label: '([\w]+)'/gm)) required.add('builder.' + (m[1] || m[2]));
  }
  for (const f of ['template-versions', 'campaign-preview', 'views/templates']) {
    for (const m of file('../assets/js/' + f + '.js').matchAll(/'((?:versions|personalPreview)\.\w+)'/g)) required.add(m[1]);
  }
  assert.ok(required.size > 100);
  for (const k of required) assert.ok(en[k] && zh[k] && keys.has(k), k);
});

test('加载视觉模板时传入原始文档，不触发数据重写，不传递无关后台数据', () => {
  const registration = {};
  const VisualEditor = load('visual-editor','VisualEditor', {
    HTMLElement: class {},
    customElements: { get() {}, define(name, ctor) { registration[name] = ctor; } },
    window: { _LM_I18N: { 'builder.edit': '编辑', 'other.key': 'ignored' } },
    document: { documentElement: { lang: 'zh-CN' } },
  });
  const ve = new VisualEditor();
  const messages = [];
  const source = { postMessage(data) { messages.push(data); } };
  ve.iframe = { contentWindow: source };
  ve._initial = { root: { type: 'EmailLayout', data: { text: 'Original' } } };
  ve._onMessage({ source: {}, data: 'visualeditor.init' });
  assert.equal(messages.length, 0);
  ve._onMessage({ source, data: 'visualeditor.init' });
  assert.equal(messages[0].initial.root.data.text,'Original');
  assert.deepEqual(Object.keys(messages[0].labels), ['builder.edit']);
  assert.equal(messages[0].lang, 'zh-CN');
});
