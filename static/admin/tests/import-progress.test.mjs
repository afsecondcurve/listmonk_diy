import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { runInNewContext } from 'node:vm';

test('有无效行的导入完成后显示 100%，不把已提交行数改成总行数', () => {
  const src = readFileSync(new URL('../assets/js/views/import.js', import.meta.url), 'utf8');
  const view = runInNewContext(`${src.replace(/^import [^;]+;/gm, '')}\ncomponent()`, { window: {}, document: { addEventListener() {} } });
  view.status = { total: 2, imported: 1, status: 'importing' };
  assert.equal(view.progress, 50);
  view.status.status = 'finished';
  assert.equal(view.progress, 100);
  assert.equal(view.status.imported, 1);
});
