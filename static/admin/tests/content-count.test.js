import test from 'node:test';
import assert from 'node:assert/strict';
import { contentCount } from '../assets/js/content-count.js';

test('中文按非空白字符统计，不把一整段当成一个词', () => {
  assert.deepEqual(contentCount(' 一封邮件。\n📩 ', 'zh-CN'), { key: 'editor.characters', n: 6 });
  assert.equal(contentCount('  \n ', 'zh-CN').n, 0);
});

test('英语保留单词计数', () => {
  assert.deepEqual(contentCount('  Hello,  world! ', 'en'), { key: 'editor.words', n: 2 });
  assert.equal(contentCount('', 'en').n, 0);
});
