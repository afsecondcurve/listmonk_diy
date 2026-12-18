import '../main.js';
import { confirm } from '../utils.js';

const root = document.querySelector('.email-quality');
const button = root.querySelector('#quality-start');
const error = root.querySelector('[data-quality-error]');
let changed = false;
root.querySelector('.quality-filter').addEventListener('input', () => {
  changed = true;
  if (button) button.disabled = true;
  const link = root.querySelector('#quality-export');
  if (link) link.hidden = true;
});
button?.addEventListener('click', async () => {
  if (changed || button.disabled) return;
  button.disabled = true;
  error.hidden = true;
  try {
    if (!await confirm(`${button.dataset.confirm} ${button.dataset.total}`, { focusCancel: true })) return;
    const response = await fetch(root.dataset.base + location.search, {
      method: 'POST', redirect: 'error', mode: 'same-origin',
      headers: { 'Content-Type': 'application/json', 'X-Quality-Check': '1' },
      body: JSON.stringify({ total: Number(button.dataset.total), confirmed: true }),
    });
    const body = await response.json();
    if (!response.ok || !/^[1-9]\d*$/.test(body.data)) {
      error.textContent = body.message || root.dataset.error;
      error.hidden = false;
      return;
    }
    location.assign(`${root.dataset.base}?job_id=${body.data}`);
  } catch {
    error.textContent = root.dataset.error;
    error.hidden = false;
  } finally {
    button.disabled = changed;
  }
});

// 只刷新当前任务；用户正在修改筛选条件或展开对话框时不打断操作。
if (root.querySelector('[data-running]')) {
  setInterval(() => {
    if (!changed && !document.hidden && !document.querySelector('dialog[open]') && !button?.disabled) location.reload();
  }, 5000);
}
