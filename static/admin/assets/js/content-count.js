export function contentCount(text, lang) {
  if (lang === 'zh-CN') {
    // 按 Unicode 码点统计非空白字符，避免表情的代理对被重复计数。
    let n = 0;
    for (const char of text) {
      if (!/\s/.test(char)) n++;
    }
    return { key: 'editor.characters', n };
  }
  return { key: 'editor.words', n: text.trim() ? text.trim().split(/\s+/).length : 0 };
}
