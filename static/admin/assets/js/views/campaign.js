import Alpine from 'alpinejs';
import { convert, htmlToText } from '../content.js';
import {
  api,
  config,
  i18n,
  ListTag,
  urls,
} from '../main.js';
import * as u from '../utils.js';
import { getAudience, confirmAudience, splitReplyHeaders, isEmailMessenger } from '../campaign-audience.js';

// Media tag for <ot-taginput> attachments.
class MediaTag {
  constructor(m) { Object.assign(this, m); }

  toString() { return this.filename; }
}

// Convert an ISO datetime to a value for <input type="datetime-local"> in local time.
function toLocalInput(iso) {
  if (!iso) {
    return '';
  }

  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) {
    return '';
  }

  const pad = (n) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

function component(camp, sel, reply = {}) {
  let audienceRequest;
  const c = camp || {};
  const isNew = !c.id;
  const mailboxes = reply.mailboxes || [];
  const saved = reply.saved || reply.custom;
  const initial = splitReplyHeaders(c.headers || []);
  const headers = saved ? initial.headers : c.headers || [];
  let savedDraft;
  let beforeUnload;
  let onNavigate;

  // Initial lists. For a new campaign, resolve optional `?list_id` query params.
  let lists = Array.isArray(c.lists) ? c.lists.slice() : [];
  if (isNew && Array.isArray(sel) && sel.length > 0) {
    lists = (window._lists || []).filter((l) => sel.includes(l.id));
  }

  return {
    isNew,
    isHeadersVisible: headers.length > 0,
    savedReply: reply.saved || (reply.custom ? initial.replies.join(', ') : ''),
    customReply: !!reply.custom,
    activeTab: 'campaign',
    contentReady: false,
    editorReady: false,
    visualTemplateId: null,
    _mediaTarget: null,

    preview: {
      title: c.name || '', url: '', loading: true, templateID: null, contentType: '', archiveMeta: '', body: '',
    },

    form: {
      id: c.id || null,
      uuid: c.uuid || '',
      status: c.status || 'draft',
      type: c.type || 'regular',
      name: c.name || '',
      subject: c.subject || '',
      from_email: c.from_email || config.from_email || '',
      reply_mailbox_id: isNew ? mailboxes.find((box) => box.is_default)?.id || 0 : (saved ? -1 : 0),
      messenger: c.messenger || 'email',
      content_type: c.content_type || 'richtext',
      tags: Array.isArray(c.tags) ? c.tags : [],
      lists: lists.map((l) => new ListTag(l)),
      template_id: c.template_id || null,
      body: c.body || '',
      body_source: c.body_source || null,
      altbody: c.altbody === undefined ? null : c.altbody,
      media: (Array.isArray(c.media) ? c.media : []).map((m) => new MediaTag(m.id ? m : { ...m, filename: `❌ ${m.filename}` })),
      headersStr: JSON.stringify(headers, null, 4),
      attribsStr: c.attribs ? JSON.stringify(c.attribs, null, 4) : '{}',
      archive: !!c.archive,
      archive_slug: c.archive_slug || '',
      archive_template_id: c.archive_template_id || null,
      archiveMetaStr: c.archive_meta ? JSON.stringify(c.archive_meta, null, 4) : '{}',
      sendLater: !!c.send_at,
      sendAtLocal: toLocalInput(c.send_at),
      testEmails: [],
    },

    init() {
      // Default the content + archive templates if none are set.
      const def = this.templatesFor('campaign').find((t) => t.is_default) || this.templatesFor('campaign')[0];
      if (def) {
        if (!this.form.template_id) {
          this.form.template_id = def.id;
        }
        if (!this.form.archive_template_id) {
          this.form.archive_template_id = def.id;
        }
      }

      savedDraft = this._draftSnapshot();
      this.$store.admin.draftGuard = {
        hasChanges: () => JSON.stringify(this._draftSnapshot()) !== JSON.stringify(savedDraft),
        skipOnce: false,
      };
      beforeUnload = (event) => {
        const guard = this.$store.admin.draftGuard;
        if (guard.skipOnce) {
          guard.skipOnce = false;
          return;
        }
        if (guard.hasChanges()) {
          event.preventDefault();
          event.returnValue = true;
        }
      };
      window.addEventListener('beforeunload', beforeUnload);

      // 站内跳转明确提供取消选项，刷新及关闭窗口仍由浏览器原生提示保护。
      onNavigate = async (event) => {
        if (event.defaultPrevented || event.button !== 0 || event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return;
        const link = event.target.closest?.('a[href]');
        if (!link || (link.target && link.target !== '_self') || link.hasAttribute('download')) return;
        const href = link.href;
        if (typeof href !== 'string' || !/^https?:/.test(href) || href.split('#')[0] === window.location.href.split('#')[0]) return;
        const guard = this.$store.admin.draftGuard;
        if (!guard.hasChanges()) return;
        event.preventDefault();
        if (await u.confirm(i18n.t('campaigns.leaveDraft'), { focusCancel: true })) {
          guard.skipOnce = true;
          window.location.assign(href);
        }
      };
      document.addEventListener('click', onNavigate);

      // Mount content editor plugins only when the 'content' tab is active.
      try {
        if (new URLSearchParams(window.location.hash.slice(1)).get('tab') === 'content') {
          this.activeTab = 'content';
          this.contentReady = true;
        }
      } catch (e) { }
      this.$root.addEventListener('ot-tab-change', (e) => {
        if (e.detail?.tab?.id) {
          this.activeTab = e.detail.tab.id;
        }
        if (e.detail?.tab?.id === 'content') {
          this.contentReady = true;
        }
      });

      // Listen for the media picker selections pushed from the dialog.
      window.addEventListener('message', (e) => {
        if (e.origin !== window.location.origin || e.source !== this.$refs.mediaFrame?.contentWindow) {
          return;
        }

        if (e.data?.type === 'media-select') {
          this.onPickMedia(e.data.media);
        }
      });
    },

    destroy() {
      audienceRequest?.abort();
      window.removeEventListener('beforeunload', beforeUnload);
      document.removeEventListener('click', onNavigate);
      this.$store.admin.draftGuard = null;
    },

    // 离开时比较表单原值，不调用会触发校验提示的 _payload()。
    _draftSnapshot() {
      const draft = { ...this.form, testEmails: undefined };
      draft.lists = draft.lists.map((l) => l.id);
      draft.media = draft.media.map((m) => m.id);
      draft.tags = draft.tags.slice();
      if (!draft.sendLater) {
        draft.sendAtLocal = '';
      }
      // 可视化编辑器加载时会重新生成 HTML，只比较可编辑的源数据。
      if (draft.content_type === 'visual' && draft.body_source) {
        try {
          draft.body_source = JSON.parse(draft.body_source);
          draft.body = undefined;
        } catch { /* 非 JSON 的旧数据保留原文比较。 */ }
      }
      return draft;
    },

    _markSaved(submitted, slug) {
      // 请求期间仍可编辑，只把提交的版本标记为已保存。
      if (slug) {
        if (this.form.archive_slug === submitted.archive_slug) {
          this.form.archive_slug = slug;
        }
        submitted.archive_slug = slug;
      }
      savedDraft = submitted;
    },

    // ===============
    // Status-based computed getters.
    get canEdit() {
      return this.isNew || ['draft', 'scheduled', 'paused'].includes(this.form.status);
    },

    get canStart() {
      return ['draft', 'paused'].includes(this.form.status) && !this.form.sendLater;
    },

    get canSchedule() {
      return ['draft', 'paused'].includes(this.form.status) && this.form.sendLater && !!this.form.sendAtLocal;
    },

    get canUnSchedule() {
      return this.form.status === 'scheduled';
    },

    get canArchive() {
      return this.form.status !== 'cancelled' && this.form.type !== 'optin';
    },

    get showEditorSpinner() {
      // Read both flags unconditionally so Alpine tracks them as dependencies even
      // on the first evaluation (when contentReady is still false). A short-circuit
      // here would drop editorReady from the dependency set, so a later editor-ready
      // event wouldn't clear the spinner.
      const { contentReady, editorReady } = this;
      return contentReady && this.form.content_type !== 'plain' && !editorReady;
    },

    templatesFor(type) {
      return (window._templates || []).filter((t) => t.type === type);
    },

    // Generate for the content-settings dropdown.
    get contentSettingsLabel() {
      const type = i18n.t(`editor.contentType.${this.form.content_type}`);

      const isVisual = this.form.content_type === 'visual';
      const tplId = isVisual ? this.visualTemplateId : this.form.template_id;
      const tpl = this.templatesFor(isVisual ? 'campaign_visual' : 'campaign').find((t) => t.id === tplId);

      return tpl ? `${type} / ${tpl.name}` : type;
    },

    onToggleSendLater() {
      // Prefill a +7 day schedule if there's no existing value.
      if (this.form.sendLater && !this.form.sendAtLocal) {
        const d = new Date();
        d.setDate(d.getDate() + 7);
        d.setHours(0, 0, 0, 0);
        this.form.sendAtLocal = toLocalInput(d.toISOString());
      }
    },

    // ===============
    // Content type switching (converts the body between formats).
    async onContentTypeChange(e) {
      const to = e.target.value;
      const from = this.form.content_type;
      if (to === from) {
        return;
      }

      // Confirm before converting a non-empty body.
      if (this.form.body && this.form.body.trim()
        && !(await u.confirm(i18n.t('editor.confirmSwitchFormat')))) {
        e.target.value = from;
        return;
      }

      const { body, bodySource } = convert(this.form.body, from, to);
      if (to === 'visual' || from === 'visual') {
        this.form.template_id = null;
      }

      // The new editor will remount. Hide it behind the spinner until it's ready.
      this.editorReady = false;
      this.form.content_type = to;
      this.form.body = body;
      this.form.body_source = bodySource;
      this.$nextTick(() => this._syncEditor());
    },

    // Push the converted body into the new editor element.
    _syncEditor() {
      const el = this.$root.querySelector('.editor-body richtext-editor, .editor-body code-editor');
      if (el) {
        el.value = this.form.body;
      }

      if (this.form.content_type === 'visual' && this.form.body_source) {
        const ve = this.$root.querySelector('visual-editor');
        if (ve) {
          try { ve.render(JSON.parse(this.form.body_source)); } catch (err) { /* noop */ }
        }
      }
    },

    // ===============
    // Save / create / test / status.

    get isEmail() {
      return isEmailMessenger(this.form.messenger);
    },

    get managedReply() {
      // 清除快照后本页仍按选择项处理，防止被忽略的手填头在下一次提交时生效。
      return this.isEmail && !!(mailboxes.length || saved);
    },

    get replyAddress() {
      if (!this.isEmail) return undefined;
      if (this.managedReply) {
        if (this.form.reply_mailbox_id === -1) return this.savedReply || i18n.t('campaigns.replyCustom');
        return mailboxes.find((box) => box.id === this.form.reply_mailbox_id)?.email || i18n.t('campaigns.replyChannel');
      }
      try {
        return splitReplyHeaders(JSON.parse(this.form.headersStr.trim() || '[]')).replies.join(', ') || i18n.t('campaigns.replyChannel');
      } catch { return i18n.t('subscribers.invalidJSON'); }
    },

    _payload() {
      let headers = [];
      const hs = (this.form.headersStr || '').trim();
      if (hs && hs !== '[]') {
        try { headers = JSON.parse(hs); } catch (e) { u.toast(e.toString(), 'danger'); return null; }
      }

      let attribs = null;
      const as = (this.form.attribsStr || '').trim();
      if (as) {
        try { attribs = JSON.parse(as); } catch (e) { u.toast(`${i18n.t('subscribers.invalidJSON')}: ${e}`, 'danger'); return null; }
      }

      let archiveMeta = {};
      if (this.form.archive && this.form.archiveMetaStr) {
        try { archiveMeta = JSON.parse(this.form.archiveMetaStr); } catch (e) { u.toast(e.toString(), 'danger'); return null; }
      }

      return {
        name: this.form.name,
        subject: this.form.subject,
        lists: this.form.lists.map((l) => l.id),
        from_email: this.form.from_email,
        messenger: this.form.messenger,
        type: 'regular',
        tags: u.normalizeTags(this.form.tags),
        send_at: (this.form.sendLater && this.form.sendAtLocal) ? new Date(this.form.sendAtLocal).toISOString() : null,
        reply_mailbox_id: this.managedReply ? this.form.reply_mailbox_id : undefined,
        headers: this.managedReply ? splitReplyHeaders(headers).headers : headers,
        attribs,
        template_id: this.form.template_id,
        content_type: this.form.content_type,
        body: this.form.body,
        body_source: this.form.body_source,
        altbody: this.form.content_type !== 'plain' ? this.form.altbody : null,
        archive: this.form.archive,
        archive_slug: this.form.archive_slug,
        archive_template_id: this.form.archive_template_id,
        archive_meta: archiveMeta,
        media: this.form.media.filter((m) => m.id).map((m) => m.id),
      };
    },

    async onCreate() {
      const p = this._payload();
      if (!p) {
        return;
      }

      const data = {
        archive_slug: this.form.subject,
        name: p.name,
        subject: p.subject,
        lists: p.lists,
        from_email: p.from_email,
        reply_mailbox_id: p.reply_mailbox_id,
        content_type: p.content_type,
        messenger: p.messenger,
        type: 'regular',
        tags: p.tags,
        send_at: p.send_at,
        headers: p.headers,
        attribs: p.attribs,
        media: p.media,
      };

      const snapshot = this._draftSnapshot();
      const d = await api('campaigns', '/campaigns', 'POST', data);
      savedDraft = snapshot;
      u.redirect(`${urls.admin}/campaigns/${d.id}#tab=content`, { message: i18n.ts('globals.messages.created', { name: d.name }) });
    },

    async onSave() {
      const p = this._payload();
      if (!p) {
        return false;
      }

      const snapshot = this._draftSnapshot();
      const d = await api('campaigns', `/campaigns/${this.form.id}`, 'PUT', p);
      if (p.reply_mailbox_id !== undefined && splitReplyHeaders(JSON.parse(snapshot.headersStr.trim() || '[]')).replies.length) {
        const cleaned = JSON.stringify(p.headers, null, 4);
        if (this.form.headersStr === snapshot.headersStr) this.form.headersStr = cleaned;
        snapshot.headersStr = cleaned;
      }
      // -1 始终指向最近保存的版本，不能在切换地址后继续显示旧快照。
      if (p.reply_mailbox_id >= 0 || !isEmailMessenger(p.messenger)) {
        this.savedReply = isEmailMessenger(p.messenger) ? splitReplyHeaders(d.headers).replies.join(', ') : '';
        this.customReply = false;
        const selected = snapshot.reply_mailbox_id;
        snapshot.reply_mailbox_id = this.savedReply ? -1 : 0;
        if (this.form.reply_mailbox_id === selected) this.form.reply_mailbox_id = snapshot.reply_mailbox_id;
      }
      this._markSaved(snapshot, d.archive_slug);
      u.toast(i18n.ts('globals.messages.updated', { name: d.name }));
      return true;
    },

    // Global Ctrl/Cmd+S handler.
    onSaveShortcut() {
      if (this.isNew) {
        this.onCreate();
      } else if (this.canEdit) {
        this.onSave();
      } else if (this.canArchive) {
        this.onSaveArchive();
      }
    },

    audienceHint: '',
    async estimateAudience() {
      audienceRequest?.abort();
      const lists = this.form.lists.map((l) => l.id);
      if (!lists.length) {
        this.audienceHint = '';
        return null;
      }
      audienceRequest = new AbortController();
      const { signal } = audienceRequest;
      this.audienceHint = i18n.t('campaigns.audienceLoading');
      const data = await getAudience(null, { lists, type: this.form.type }, signal).catch(() => null);
      if (signal.aborted) return null;
      if (!data) {
        this.audienceHint = i18n.t('campaigns.audienceError');
        return null;
      }
      this.audienceHint = data.count === 0 ? i18n.t('campaigns.audienceEmpty')
        : i18n.ts('campaigns.audienceEstimate', { count: u.formatNumber(data.count) });
      return { count: data.count, lists: new Set(lists).size };
    },

    starting: false,
    async onStart() {
      if (this.starting || (!this.canStart && !this.canSchedule)) return;
      this.starting = true;
      try {
        const status = this.canStart ? 'running' : 'scheduled';
        if (this.form.status === 'draft') {
          const draft = JSON.stringify(this._draftSnapshot());
          const audience = await this.estimateAudience();
          if (!audience || draft !== JSON.stringify(this._draftSnapshot())) {
            u.toast(i18n.t('campaigns.audienceError'), 'danger');
            return;
          }
          if (!(await confirmAudience({
            ...audience, name: this.form.name, send_at: this.form.sendLater ? this.form.sendAtLocal : null,
            reply_to: this.replyAddress,
          }))) return;
        } else if (!(await u.confirm())) {
          return;
        }

        if (!(await this.onSave()) || this.$store.admin.draftGuard.hasChanges()) return;
        await api('campaigns', `/campaigns/${this.form.id}/status`, 'PUT', { status });
        u.redirect(`${urls.admin}/campaigns`, { message: i18n.ts('globals.messages.statusChanged', { name: this.form.name, status: i18n.t(`globals.terms.${status}`) }) });
      } finally {
        this.starting = false;
      }
    },

    async onUnschedule() {
      if (!(await u.confirm())) {
        return;
      }

      await api('campaigns', `/campaigns/${this.form.id}/status`, 'PUT', { status: 'draft' });
      u.reload();
    },

    async onTest() {
      if (this.isNew) {
        return;
      }

      const p = this._payload();
      if (!p) {
        return;
      }

      await api('campaigns.test', `/campaigns/${this.form.id}/test`, 'POST', {
        ...p,
        id: this.form.id,
        subscribers: this.form.testEmails,
      });
      u.toast(i18n.t('campaigns.testSent'));
    },

    async onSaveArchive() {
      let meta = {};
      try { meta = JSON.parse(this.form.archiveMetaStr || '{}'); } catch (e) { u.toast(e.toString(), 'danger'); return; }

      const snapshot = {
        ...savedDraft,
        archive: this.form.archive,
        archive_template_id: this.form.archive_template_id,
        archiveMetaStr: this.form.archiveMetaStr,
        archive_slug: this.form.archive_slug,
      };
      const d = await api('campaigns', `/campaigns/${this.form.id}/archive`, 'PUT', {
        archive: this.form.archive,
        archive_template_id: this.form.archive_template_id,
        archive_meta: meta,
        archive_slug: this.form.archive_slug,
      });
      this._markSaved(snapshot, d.archive_slug);

      u.toast(i18n.t('globals.messages.done'));
    },

    // ===============
    // Alt body / headers / archive meta helpers.
    onAddAltBody() {
      this.form.altbody = htmlToText(this.form.body || '');
    },

    async onRemoveAltBody() {
      if (await u.confirm()) {
        this.form.altbody = null;
      }
    },

    onFillArchiveMeta() {
      const s = `{"email": "email@domain.com", "name": "${i18n.t('globals.fields.name')}", "attribs": {}}`;
      this.form.archiveMetaStr = JSON.stringify(JSON.parse(s), null, 4);
    },

    async onImportVisualTpl() {
      if (!this.visualTemplateId) {
        return;
      }

      if (!(await u.confirm(i18n.t('globals.messages.confirmOverwriteContent')))) {
        return;
      }

      const d = await api('templates', `/templates/${this.visualTemplateId}`);
      this.form.body = d.body;
      this.form.body_source = d.body_source;

      const ve = this.$root.querySelector('visual-editor');
      if (ve && d.body_source) {
        try { ve.render(JSON.parse(d.body_source)); } catch (err) { /* noop */ }
      }
    },

    // ===============
    // Preview via the reusable campaign-preview dialog.
    onPreviewContent() {
      this.preview.title = this.form.name;
      this.preview.loading = true;
      this.preview.url = `${urls.api}/campaigns/${this.form.id}/preview`;
      this.preview.templateID = this.form.template_id || '';
      this.preview.contentType = this.form.content_type;
      this.preview.archiveMeta = '';
      this.preview.body = this.form.body || '';
      this.$refs.previewDialog.showModal();
      this.$nextTick(() => this.$refs.previewForm.submit());
    },

    onPreviewArchive() {
      this.preview.title = this.form.name;
      this.preview.loading = true;
      this.preview.url = `${urls.api}/campaigns/${this.form.id}/preview/archive`;
      this.preview.templateID = this.form.archive_template_id || '';
      this.preview.contentType = this.form.content_type;
      this.preview.archiveMeta = this.form.archiveMetaStr;
      this.preview.body = '';
      this.$refs.previewDialog.showModal();
      this.$nextTick(() => this.$refs.previewForm.submit());
    },

    onPreviewClose() {
      this.$refs.previewFrame.removeAttribute('src');
      this.preview.loading = true;
    },

    // ===============
    // Media picker.
    _openMedia(target) {
      this._mediaTarget = target;
      this.$refs.mediaFrame.src = `${urls.admin}/campaigns/media/fragment?t=${Date.now()}`;
      this.$refs.mediaDialog.showModal();
    },

    onOpenMedia(target) {
      this._openMedia(target);
    },

    onEditorMedia(e) {
      this._openMedia(e.type === 'richtext-media' ? e.detail.cb : 'visual');
    },

    onMediaClose() {
      this._mediaTarget = null;
    },

    onPasteAttachment(m) {
      if (this.canEdit && !this.form.media.some((x) => x.id === m.id)) {
        this.form.media.push(new MediaTag(m));
        u.toast(i18n.ts('campaigns.attachmentAdded', { name: m.filename }), 'success');
      }
    },

    onPickMedia(m) {
      const t = this._mediaTarget;
      if (typeof t === 'function') {
        t(m.url);
      } else if (t === 'visual') {
        const ve = this.$root.querySelector('visual-editor');
        if (ve) {
          ve.insertMedia(m.url);
        }
      } else if (t === 'attach' && !this.form.media.some((x) => x.id === m.id)) {
        this.form.media.push(new MediaTag({
          id: m.id, filename: m.filename, url: m.url, thumb_url: m.thumb_url, created_at: m.created_at,
        }));
      }

      this.$refs.mediaDialog.close();
    },

    fileExt(filename) {
      const i = (filename || '').lastIndexOf('.');
      return i > 0 ? filename.slice(i + 1).toUpperCase() : '';
    },

    // Used for the attachment gallery captions to match the server-rendered media gallery.
    niceDate: u.niceDate,

    // Remove an attachment. It's persisted only when the campaign is saved.
    async onDeleteAttachment(m) {
      if (!(await u.confirm())) {
        return;
      }
      this.form.media = this.form.media.filter((x) => x !== m);
    },
  };
}

document.addEventListener('alpine:init', () => {
  Alpine.data('campaignView', component);
}, { once: true });
