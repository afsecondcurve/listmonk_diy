import assert from 'node:assert/strict';
import test from 'node:test';
import { niceDate } from '../assets/js/utils.js';

test('日期按当前后台语言显示，保留省略年份和时间选项', () => {
  const date = '2026-03-04T05:06:00';
  globalThis.document = { documentElement: { lang: 'zh-CN' } };
  try {
    assert.equal(niceDate(date), '2026-03-04');
    assert.equal(niceDate(date, true, true), '03-04 05:06');
    assert.equal(niceDate('invalid'), '');
    document.documentElement.lang = 'en';
    assert.equal(niceDate(date, true), 'Wed, 04 Mar 2026, 05:06');
  } finally {
    delete globalThis.document;
  }
});
