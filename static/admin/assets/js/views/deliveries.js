import { reload } from '../utils.js';

const dialog = document.getElementById('delivery-action');
const form = dialog.querySelector('form');
const error = form.querySelector('[data-error]');
const submit = form.querySelector('button[type=submit]');
let record;

for (const button of document.querySelectorAll('[data-delivery-action]')) {
  button.addEventListener('click', () => {
    if (submit.disabled) return;
    record = button.dataset;
    const retry = record.deliveryAction === 'failed';
    form.reset();
    error.hidden = true;
    for (const el of form.querySelectorAll('[data-retry]')) el.hidden = !retry;
    for (const el of form.querySelectorAll('[data-resolve]')) el.hidden = retry;
    form.querySelector('fieldset').disabled = retry;
    form.querySelector('[data-task-name]').textContent = record.task;
    form.querySelector('[data-address]').textContent = record.email;
    form.querySelector('[data-message-id]').textContent = record.message;
    dialog.showModal();
  });
}

form.querySelector('button[type=button]').addEventListener('click', () => dialog.close());
form.addEventListener('submit', async (event) => {
  event.preventDefault();
  if (submit.disabled || !record) return;
  const fields = new FormData(form);
  submit.disabled = true;
  error.hidden = true;
  try {
    const resp = await fetch(form.getAttribute('action'), {
      method: 'POST', redirect: 'error',
      headers: { 'Content-Type': 'application/json', 'X-Delivery-Action': '1' },
      body: JSON.stringify({
        campaign_id: Number(record.campaign), subscriber_id: Number(record.subscriber),
        action: record.deliveryAction === 'failed' ? 'retry' : fields.get('decision'),
        email: record.email, version: record.version, note: fields.get('note'), confirmed: fields.has('confirmed'),
      }),
    });
    const body = await resp.json();
    if (!resp.ok || !body.data?.message) {
      error.textContent = body.message || error.dataset.error;
      error.hidden = false;
      return;
    }
    dialog.close();
    reload({ message: body.data.message });
  } catch {
    error.textContent = error.dataset.error;
    error.hidden = false;
  } finally {
    submit.disabled = false;
  }
});
