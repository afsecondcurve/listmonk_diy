import { versionHistory, templateRequest } from '../template-versions.js';
import Alpine from 'alpinejs';
import {
  api,
  urls,
  i18n,
} from '../main.js';
import * as u from '../utils.js';

// previewMixin provides the shared state + handlers for the template-preview dialog.
function previewMixin() {
  return {
    preview: {
      title: '', url: '', templateType: '', body: '', loading: true,
    },

    // Preview a saved template by id (GET into the iframe).
    onPreview(id, name) {
      this.preview = {
        title: name, url: `${urls.api}/templates/${id}/preview`, templateType: '', body: '', loading: true,
      };
      this.$refs.previewDialog.showModal();
      this.$nextTick(() => { this.$refs.previewFrame.src = this.preview.url; });
    },

    onPreviewClose() {
      this.$refs.previewFrame.removeAttribute('src');
      this.preview.loading = true;
    },
  };
}

// templatesView is the templates list page component.
function templatesView() {
  return {
    ...previewMixin(),

    // Clone a template by fetching its full body and creating a copy.
    async onClone(id, name) {
      const newName = window.prompt(i18n.t('globals.fields.name'), i18n.ts('globals.messages.copyOf', { name }));
      if (!newName) {
        return;
      }

      const t = await api('templates', `/templates/${id}`);
      const data = await api('templates', '/templates', 'POST', {
        name: newName,
        type: t.type,
        subject: t.subject,
        body: t.body,
        body_source: t.body_source,
      });
      u.reload({ message: i18n.ts('globals.messages.created', { name: data.name }) });
    },

    async onSetDefault(id, name) {
      if (!(await u.confirm())) {
        return;
      }
      await api('templates', `/templates/${id}/default`, 'PUT');
      u.reload({ message: i18n.ts('globals.messages.created', { name }) });
    },

    async onDelete(id, name, version) {
      if (!(await u.confirm(i18n.ts('versions.confirmDelete', { name, count: version }), { focusCancel: true }))) {
        return;
      }
      try {
        await templateRequest(this.$root.dataset.api + '/' + id + '?version=' + version, 'DELETE');
      } catch (err) {
        u.toast(i18n.t(err.status === 409 ? 'versions.deleteConflict' : 'versions.loadError'), 'danger');
        return;
      }
      u.reload({ message: i18n.ts('globals.messages.deleted', { name }) });
    },
  };
}

// templateForm is the add/edit template form page component.
function templateForm(tpl, isNew) {
  const t = tpl || {};
  let beforeUnload;
  let original;

  return {
    ...previewMixin(),
    ...versionHistory(t),
    isNew,
    version: t.version || 0,
    note: '',
    saveError: '',
    saving: false,

    form: {
      id: t.id || null,
      name: t.name || '',
      type: t.type || 'campaign',
      subject: t.subject || '',
      body: t.body || '',
      body_source: t.body_source || null,
    },

    // Preview the current (unsaved) body by POSTing it to the preview endpoint.
    onPreviewBody() {
      this.preview = {
        title: this.form.name, url: `${urls.api}/templates/preview`, templateType: this.form.type, body: this.form.body || '', loading: true,
      };
      this.$refs.previewDialog.showModal();
      this.$nextTick(() => this.$refs.previewForm.submit());
    },

    hasChanges() {
      return JSON.stringify(this.form) !== original || !!this.note;
    },
    destroy() {
      window.removeEventListener('beforeunload', beforeUnload);
      this.$store.admin.draftGuard = null;
    },
    init() {
      original = JSON.stringify(this.form);
      this.$store.admin.draftGuard = { hasChanges: () => this.hasChanges(), skipOnce: false };
      beforeUnload = (e) => {
        const guard = this.$store.admin.draftGuard;
        if (guard.skipOnce) { guard.skipOnce = false; return; }
        if (guard.hasChanges()) { e.preventDefault(); e.returnValue = true; }
      };
      window.addEventListener('beforeunload', beforeUnload);
      // Listen for the media picker selections pushed from the dialog.
      window.addEventListener('message', (e) => {
        if (e.origin !== window.location.origin || e.source !== this.$refs.mediaFrame?.contentWindow) {
          return;
        }

        if (e.data?.type === 'media-select') {
          this.$root.querySelector('visual-editor')?.insertMedia(e.data.media.url);
          this.$refs.mediaDialog.close();
        }
      });
    },

    onEditorMedia() {
      this.$refs.mediaFrame.src = `${urls.admin}/campaigns/media/fragment?t=${Date.now()}`;
      this.$refs.mediaDialog.showModal();
    },

    onMediaClose() {},

    onSaveShortcut() {
      if (!this.$root.querySelector('dialog[open]')) this.onSubmit();
    },

    async onSubmit() {
      if (this.saving || !this.$root.querySelector('[data-testid="btn-save"]')) return;
      if (this.form.type === 'tx' && !this.form.subject.trim()) {
        this.saveError = i18n.t('versions.emptySubject');
        return;
      }
      this.saving = true;
      this.saveError = '';
      const snapshot = JSON.stringify(this.form);
      const note = this.note;
      const endpoint = this.$root.dataset.api + (this.isNew ? '' : '/' + this.form.id);
      try {
        const data = await templateRequest(endpoint, this.isNew ? 'POST' : 'PUT', {
          ...this.form, version: this.version, note,
        });
        const unchanged = this.version === data.version;
        original = snapshot;
        this.version = data.version;
        if (this.note === note) this.note = '';
        if (this.hasChanges()) {
          this.form.id = data.id;
          this.isNew = false;
          u.toast(i18n.ts('globals.messages.updated', { name: data.name }), 'success');
          return;
        }
        if (this.isNew) u.redirect(this.$root.dataset.list, { message: i18n.ts('globals.messages.created', { name: data.name }) });
        else u.reload({ message: unchanged ? i18n.t('versions.unchanged') : i18n.ts('globals.messages.updated', { name: data.name }) });
      } catch (err) {
        this.saveError = i18n.t(err.status === 409 ? 'versions.conflict' : err.status === 400 ? 'versions.invalidBody' : 'versions.saveError');
        u.toast(this.saveError, 'danger');
      } finally { this.saving = false; }
    },
  };
}

document.addEventListener('alpine:init', () => {
  Alpine.data('templatesView', templatesView);
  Alpine.data('templateForm', templateForm);
}, { once: true });
