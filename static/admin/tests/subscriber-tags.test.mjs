import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import { runInNewContext } from 'node:vm';

function page(fetch) {
  const source = readFileSync(new URL('../assets/js/subscriber-tags.js', import.meta.url), 'utf8');
  return runInNewContext(`${source.replace('export ', '')}\nsubscriberTags('/mail/admin/subscribers', 7)`, { fetch });
}

test('标签按单个联系人独立保存，筛选链接保留子路径和特殊字符', async () => {
  const calls = [];
  const tag = '优先 + #1&?';
  const view = page(async (url, opts) => {
    calls.push({ url, ...opts });
    const tags = calls.length === 2 ? [tag] : [];
    return { ok: true, json: async () => ({ data: { tags, suggestions: ['First'] } }) };
  });
  await view.init();
  assert.deepEqual(view.suggestions, ['First']);
  view.draft = tag;
  await view.change('add', view.draft);
  assert.equal(calls[1].url, '/mail/admin/subscribers/7/tags');
  assert.equal(calls[1].headers['X-Subscriber-Tags'], '1');
  assert.deepEqual(JSON.parse(calls[1].body), { action: 'add', tag });
  assert.equal(view.draft, '');
  assert.equal(view.filterURL(view.tags[0]), `/mail/admin/subscribers/segments?tag=${encodeURIComponent(tag)}`);
  await view.change('remove', tag);
  assert.deepEqual(JSON.parse(calls[2].body), { action: 'remove', tag });
  assert.equal(view.tags.length, 0);
});

test('保存时防止重复提交，失败保留草稿和原标签', async () => {
  let calls = 0;
  const view = page(async () => {
    calls++;
    if (calls === 1) return { ok: true, json: async () => ({ data: { tags: ['A'], suggestions: [] } }) };
    return { ok: false, status: 409 };
  });
  await view.init();
  view.draft = 'B';
  await Promise.all([view.change('add', 'B'), view.change('add', 'B')]);
  assert.equal(calls, 2);
  assert.equal(view.error, 'limit');
  assert.deepEqual(view.tags, ['A']);
  assert.equal(view.draft, 'B');
  assert.equal(view.busy, false);
});
