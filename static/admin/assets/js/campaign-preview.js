import { i18n } from './main.js';

const initialPreview = () => ({
  title: '', mobile: false, archive: false, mode: 'sample', loading: false,
  results: [], index: -1, cursors: [0], more: false, search: '', error: '',
  custom: { name: 'Alex', email: 'alex@example.invalid', attribs: '{"company":"Example"}' },
  subject: '', from: '', url: '', body: '', templateID: '', contentType: '', archiveMeta: '',
});

// The list and editor share the same dialog. Never store a preview recipient in the draft.
export function campaignPreview() {
  let request;
  let draft;
  let endpoint;
  return {
    preview: initialPreview(),
    previewContact() { return this.preview.results[this.preview.index]; },
    previewStatus(key) { return i18n.t('globals.terms.' + key); },

    onPreview(id, name) {
      this.openPreview(id, name, null);
    },
    onPreviewContent() {
      this.openPreview(this.form.id, this.form.name, this.form);
    },
    openPreview(id, name, form) {
      this.preview = { ...initialPreview(), title: name };
      endpoint = this.$refs.previewDialog.dataset.api + '/' + id + '/preview';
      draft = form;
      this.$refs.previewDialog.showModal();
      this.refreshPreview();
    },
    onPreviewArchive() {
      this.onPreviewClose();
      this.preview = {
        ...initialPreview(), archive: true, title: this.form.name, loading: true,
        url: this.$refs.previewDialog.dataset.api + '/' + this.form.id + '/preview/archive',
        templateID: this.form.archive_template_id || '', contentType: this.form.content_type,
        archiveMeta: this.form.archiveMetaStr,
      };
      this.$refs.previewDialog.showModal();
      this.$nextTick(() => this.$refs.previewForm.submit());
    },
    clearPreview() {
      request?.abort();
      this.preview.error = '';
      this.preview.subject = '';
      this.preview.from = '';
      this.$refs.previewFrame.removeAttribute('srcdoc');
      this.$refs.previewFrame.removeAttribute('src');
    },
    onPreviewClose() {
      this.clearPreview();
      this.preview = initialPreview();
      draft = null;
    },
    refreshPreview() {
      if (!this.$refs.previewDialog.open || this.preview.archive) return;
      this.preview.cursors = [0];
      this.preview.results = [];
      this.preview.index = -1;
      this.preview.more = false;
      if (this.preview.mode === 'subscriber') this.loadContacts();
      else this.renderPreview();
    },
    async previewRequest(suffix, params) {
      this.clearPreview();
      const active = new AbortController();
      request = active;
      const p = this.preview;
      p.loading = true;
      if (draft) params.list_ids = JSON.stringify(draft.lists.map((l) => l.id));
      try {
        const r = await fetch(endpoint + suffix, {
          method: 'POST', body: new URLSearchParams(params), signal: active.signal, cache: 'no-store',
        });
        if (!r.ok) throw new Error();
        const result = (await r.json()).data;
        if (!active.signal.aborted) return result;
      } catch {
        if (!active.signal.aborted) p.error = i18n.t('personalPreview.error');
      } finally {
        if (!active.signal.aborted) p.loading = false;
      }
    },
    async loadContacts(last = false) {
      const p = this.preview;
      p.results = [];
      p.index = -1;
      p.more = false;
      const data = await this.previewRequest('/subscribers', { search: p.search, after: p.cursors.at(-1) });
      if (!data) return;
      p.results = data.results;
      p.more = data.more;
      if (!p.results.length) {
        p.index = -1;
        p.error = i18n.t('personalPreview.noMatch');
        return;
      }
      p.index = last ? p.results.length - 1 : 0;
      this.renderPreview();
    },
    stepPreview(step) {
      const p = this.preview;
      const i = p.index + step;
      if (i < 0 && p.cursors.length > 1) {
        p.cursors.pop();
        this.loadContacts(true);
      } else if (i === p.results.length && p.more) {
        p.cursors.push(p.results.at(-1).id);
        this.loadContacts();
      } else if (p.results[i]) {
        p.index = i;
        this.renderPreview();
      }
    },
    async renderPreview() {
      const p = this.preview;
      const params = { preview_mode: p.mode };
      if (draft) Object.assign(params, {
        template_id: draft.template_id || '', content_type: draft.content_type, body: draft.body || '',
        subject: draft.subject, from_email: draft.from_email,
      });
      if (p.mode === 'subscriber') {
        if (!this.previewContact()) return;
        params.subscriber_id = this.previewContact().id;
      } else if (p.mode === 'custom') {
        try {
          const data = JSON.parse(p.custom.attribs || '{}');
          if (!data || typeof data !== 'object' || Array.isArray(data) || !p.custom.email.includes('@')) throw new Error();
        } catch {
          this.clearPreview();
          p.loading = false;
          p.error = i18n.t('personalPreview.badInput');
          return;
        }
        Object.assign(params, p.custom);
      }
      const data = await this.previewRequest('', params);
      if (!data) return;
      p.subject = data.subject;
      p.from = data.from;
      this.$refs.previewFrame.srcdoc = data.body;
    },
  };
}
