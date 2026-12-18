import { i18n } from '../main.js';
import { confirm, setI18n } from '../utils.js';
setI18n(i18n);

const root = document.querySelector('.segments');
const filters = root.querySelector('#segment-filters');
const save = root.querySelector('#save-segment');
const alert = root.querySelector('[role=alert]');
const changed = root.querySelector('[role=status]');
let pending = false;

function showError(message) {
  alert.textContent = message;
  alert.hidden = false;
}

const keyInput = filters.querySelector('input[name=key]');
const valueField = filters.querySelector('[data-value]');
const valueInput = filters.querySelector('input[name=value]');

function syncValueField() {
  const hasKey = !!keyInput.value.trim();
  valueField.hidden = !hasKey;
  if (!hasKey) { valueInput.value = ''; }
}
keyInput.addEventListener('input', syncValueField);
syncValueField();

filters.addEventListener('input', () => {
  changed.hidden = false;
  alert.hidden = true;
});

async function change(request) {
  if (pending) return;
  pending = true;
  try {
    const response = await fetch(filters.action, {
      method: 'POST', mode: 'same-origin', redirect: 'error',
      headers: { 'Content-Type': 'application/json', 'X-Segment': '1' },
      body: JSON.stringify(request),
    });
    const result = await response.json();
    if (!response.ok || !result.data) return showError(result.message || root.dataset.error);
    window.location.assign(request.action === 'save' ? `${filters.action}?segment=${result.data}` : filters.action);
  } catch {
    showError(root.dataset.error);
  } finally {
    pending = false;
  }
}

save.addEventListener('submit', (event) => {
  event.preventDefault();
  const values = Object.fromEntries(new FormData(filters));
  if (!Object.values(values).some(v => v.trim()) || !!values.key.trim() !== !!values.value.trim()) {
    return showError(root.dataset.invalid);
  }
  change({ action: 'save', name: save.querySelector('input').value.trim(), filters: values });
});

for (const remove of root.querySelectorAll('[data-delete]')) remove.addEventListener('click', async () => {
  if (await confirm(`${remove.dataset.name} · ${remove.dataset.confirm}`, { focusCancel: true })) {
    change({ action: 'delete', id: Number(remove.dataset.delete) });
  }
});
