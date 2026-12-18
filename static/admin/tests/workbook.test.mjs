import assert from 'node:assert/strict';
import { test } from 'node:test';
import { workbookView, issuesCSV } from '../assets/js/workbook.js';

const config = { base: '/prefix/admin/subscribers/import/workbook', qualityBase: '/prefix/admin/subscribers/quality', fileError: 'file', requestError: 'retry', commitError: 'check' };
const lists = [{ id: 7, name: 'A', optin: 'double' }, { id: 9, name: 'B', optin: 'single' }];
const file = new File(['fixture'], 'sample.XLSX');
const inspect = { headers: ['mail', 'city'], mapping: ['email', 'attr:城市'], sample: [['a@example.invalid', '杭州']] };
const preview = { total: 2, valid: 1, invalid: 1, existing: 0, duplicates: 0, token: 'test', targets: [{ id: 7, name: 'Renamed', optin: 'single' }] };
const ok = (data) => Response.json({ data });

function page(t, ...responses) {
  const calls = [];
  t.mock.method(globalThis, 'fetch', async (url, options) => {
    calls.push({ url, ...options, params: JSON.parse(options.body.get('params')) });
    return responses.shift();
  });
  const view = workbookView(config, lists, lists.slice(0, 1));
  view.chooseFile(file);
  return { view, calls };
}

test('原文件、子路径、预检凭据与所选列表贯穿向导，重复点击只提交一次', async (t) => {
  const { view, calls } = page(t, ok(inspect), ok(preview), ok({ ...preview, imported: 1 }));
  await view.request('inspect');
  assert.equal(view.step, 'mapping');
  assert.deepEqual(view.mapping, inspect.mapping);
  view.fields[1].key = 'town';
  view.next();
  await view.request('preview');
  assert.equal(view.step, 'preview');
  assert.deepEqual(view.result.targets, preview.targets);
  await view.request('commit');
  assert.equal(calls.length, 2);
  view.consent = true;
  await Promise.all([view.request('commit'), view.request('commit')]);
  await view.request('commit');
  assert.equal(view.step, 'done');
  assert.equal(view.result.imported, 1);
  assert.equal(view.qualityJobURL, '');
  assert.deepEqual(calls.map((c) => c.params.stage), ['inspect', 'preview', 'commit']);
  for (const call of calls) {
    assert.equal(call.url, config.base);
    assert.equal(call.headers['X-Workbook-Import'], '1');
    assert.equal(await call.body.get('file').text(), 'fixture');
    assert.equal(call.params.confirmed, call.params.stage === 'commit');
  }
  assert.equal(calls[1].params.quality, false);
  assert.deepEqual(calls[2].params, { stage: 'commit', mapping: ['email', 'attr:town'], lists: [7], token: 'test', confirmed: true, quality: false });
});

test('质量检查须与预检一致，重新上传后默认关闭', async (t) => {
  const { view, calls } = page(t, ok(inspect), ok({ ...preview, quality: true }), ok({ imported: 1 }));
  await view.request('inspect');
  view.next();
  assert.equal(view.quality, false);
  view.quality = true;
  await view.request('preview');
  assert.equal(calls[1].params.quality, true);
  view.consent = true;
  view.quality = false;
  await view.request('commit');
  assert.equal(calls.length, 2);
  view.quality = true;
  await view.request('commit');
  assert.equal(calls[2].params.quality, true);
  view.back();
  assert.equal(view.quality, false);
});

test('入队完成后仅链接到带子路径的数字任务，保留大整数精度', async (t) => {
  const id = '9007199254740993';
  const { view } = page(t, ok(inspect), ok({ ...preview, quality: true }), ok({ imported: 1, quality_job_id: id }));
  await view.request('inspect');
  view.next();
  view.quality = true;
  await view.request('preview');
  assert.equal(view.qualityJobURL, '');
  view.consent = true;
  await view.request('commit');
  assert.equal(view.qualityJobURL, `/prefix/admin/subscribers/quality?job_id=${id}`);
  view.result.quality_job_id = '1&other=2';
  assert.equal(view.qualityJobURL, '');
});

test('文件、映射和列表不合规时阻止下一步', async (t) => {
  const { view, calls } = page(t, ok(inspect));
  for (const bad of [new File([], 'a.xlsx'), new File(['a'], 'a.xls'), { name: 'a.xlsx', size: 5242881 }]) {
    view.chooseFile(bad);
    await view.request('inspect');
    assert.equal(view.error, config.fileError);
  }
  assert.equal(calls.length, 0);
  view.chooseFile(file);
  await view.request('inspect');
  for (const key of ['', 'a b', 'a'.repeat(65), 'Prototype', '__proto__', 'constructor']) {
    view.fields[1].key = key;
    assert.equal(view.mappingValid, false);
  }
  view.fields[1].key = 'City';
  view.fields.push({ type: 'attr', key: 'city' });
  assert.equal(view.mappingValid, false);
  view.fields[2].type = 'email';
  assert.equal(view.mappingValid, false);
  view.fields[2].type = 'ignore';
  view.next();
  view.selected = [];
  await view.request('preview');
  view.selected = Array.from({ length: 21 }, (_, i) => i + 1);
  await view.request('preview');
  assert.equal(calls.length, 1);
});

test('离开映射流程后丢弃过期响应', async (t) => {
  const pending = Promise.withResolvers();
  const { view } = page(t, pending.promise);
  const first = view.request('inspect');
  view.destroy();
  pending.resolve(ok(inspect));
  await first;
  assert.equal(view.step, 'upload');
});

test('零可新增或回退后不可提交；提交失败必须重新预检', async (t) => {
  const { view, calls } = page(t, ok(inspect), ok({ ...preview, valid: 0 }), ok(preview), Response.json({ message: 'expired' }, { status: 409 }));
  await view.request('inspect');
  view.next();
  await view.request('preview');
  await view.request('commit');
  assert.equal(calls.length, 2);
  view.back();
  await view.request('commit');
  await view.request('preview');
  view.consent = true;
  await view.request('commit');
  await view.request('commit');
  assert.equal(view.consent, false);
  assert.equal(view.step, 'lists');
  assert.equal(view.error, 'expired');
  assert.equal(calls.length, 4);
});

test('提交响应无法解析时，清除凭据并提示先核对导入结果', async (t) => {
  const { view } = page(t, ok(inspect), ok(preview), new Response('not json'));
  await view.request('inspect');
  view.next();
  await view.request('preview');
  view.consent = true;
  await view.request('commit');
  assert.equal(view.error, config.commitError);
  assert.equal(view.step, 'lists');
  assert.equal(view.result.token, undefined);
});

test('原因 CSV 只导出行号与原因，转义引号和公式', () => {
  const csv = issuesCSV([{ row: 3, reason: '=1,"x"', email: 'a@example.invalid' }], '行号', '原因');
  assert.equal(csv, '\uFEFF"行号","原因"\r\n"3","\'=1,""x"""');
});
