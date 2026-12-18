import Alpine from 'alpinejs';
import { i18n } from '../main.js';
import { niceDate } from '../utils.js';

function replyMailboxes(url, confirmDelete, imapUrl) {
  return {
    boxes: [],
    email: '',
    busy: false,
    ready: false,
    error: '',
    configs: null,
    expanded: null,
    host: '',
    imapMessage: '',
    imapError: '',
    niceDate,

    init() {
      return this.change();
    },

    async loadIMAP() {
      try {
        const response = await fetch(imapUrl, { redirect: 'error', mode: 'same-origin', cache: 'no-store' });
        const { data } = await response.json();
        if (!response.ok || !Array.isArray(data)) throw new Error();
        this.configs = Object.fromEntries(data.map(row => [row.mailbox_id, row]));
      } catch {
        // 无法读取状态时不允许覆盖连接，但仍可单独管理收件地址。
        this.configs = null;
        this.expanded = null;
      }
    },

    toggleIMAP(box) {
      if (this.busy || !this.ready || !this.configs) return;
      this.expanded = this.expanded === box.id ? null : box.id;
      this.host = this.configs[this.expanded]?.host || '';
      this.imapMessage = '';
      this.imapError = '';
    },

    async runIMAP(action, box, input) {
      if (!imapUrl || this.busy || !this.ready || this.expanded !== box.id || !this.configs) return;
      if (!['save', 'test', 'sync', 'disable', 'clear'].includes(action)) return;
      const config = this.configs[box.id];
      if ((action === 'sync' || action === 'disable') && !config?.enabled) return;
      if (action === 'clear' && !window.confirm(`${box.email}\n\n${i18n.t('replyIMAP.confirmClear')}`)) return;
      this.imapMessage = '';
      this.imapError = '';
      const payload = { action, mailbox_id: box.id };
      // 授权码不绑定到 Alpine 状态，只有测试和保存会提交；收起面板时 x-if 销毁输入框。
      if (action === 'test' || action === 'save') {
        payload.host = this.host.trim().toLowerCase();
        payload.password = input.value;
      }
      input.value = '';
      if ('host' in payload && (!payload.host || (!payload.password && payload.host !== config?.host))) {
        this.imapError = i18n.t('replyIMAP.required');
        return;
      }
      this.busy = true;
      try {
        const response = await fetch(imapUrl, {
          method: 'POST', mode: 'same-origin', redirect: 'error',
          headers: { 'Content-Type': 'application/json', 'X-Reply-IMAP': '1' },
          body: JSON.stringify(payload),
        });
        const body = await response.json();
        if (response.ok && body.data?.message) this.imapMessage = body.data.message;
        else this.imapError = body.message || i18n.t('replyIMAP.error');
      } catch {
        this.imapError = i18n.t('replyIMAP.error');
      } finally {
        if (action !== 'test') {
          await this.loadIMAP();
          if (!this.imapError) this.host = this.configs?.[box.id]?.host || '';
        }
        this.busy = false;
      }
    },

    async change(action, box) {
      if (this.busy || (action && !this.ready)) return;
      if (action === 'delete' && !window.confirm(`${box.email}\n\n${confirmDelete}`)) return;
      this.busy = true;
      this.expanded = null;
      this.error = '';
      try {
        const options = { redirect: 'error', mode: 'same-origin' };
        if (action) {
          options.method = 'POST';
          options.headers = { 'Content-Type': 'application/json', 'X-Reply-Mailbox': '1' };
          options.body = JSON.stringify(action === 'add' ? { action, email: this.email } : { action, id: box.id });
        }
        const response = await fetch(url, options);
        if (!response.ok) {
          this.error = ({ 400: 'invalid', 409: 'duplicate' })[response.status] || 'error';
          return;
        }
        const { data } = await response.json();
        if (!Array.isArray(data)) {
          this.error = 'error';
          return;
        }
        this.boxes = data;
        this.ready = true;
        if (action === 'add') this.email = '';
        if (imapUrl && data.length) await this.loadIMAP();
      } catch {
        this.error = 'error';
      } finally {
        if (this.error === 'error') this.ready = false;
        this.busy = false;
      }
    },
  };
}

document.addEventListener('alpine:init', () => {
  Alpine.data('replyMailboxes', replyMailboxes);
}, { once: true });
