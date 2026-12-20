import Alpine from 'alpinejs';
import { lineChart } from '../charts.js';
import { subscriberTags } from '../subscriber-tags.js';
import {
  api,
  urls,
  i18n,
  ListTag,
} from '../main.js';
import * as u from '../utils.js';

function component(sub = null) {
  // The current view's filters are injected by the template.
  const filters = window._filters || {};
  filters.listIDs = (filters.listIDs || []).filter((id) => id !== '').map(Number);

  // Init a fresh form payload.
  const makeForm = () => ({
    id: null,
    uuid: '',
    email: '',
    name: '',
    status: 'enabled',
    lists: [],
    preconfirm: false,
    strAttribs: '{}',
  });
  const makeFormFromSub = (s) => ({
    ...makeForm(),
    ...s,
    lists: (Array.isArray(s.lists) ? s.lists : []).map((l) => new ListTag(l)),
    strAttribs: JSON.stringify(s.attribs || {}, null, 4),
  });

  return {
    subscriberFilters: filters,
    // 表单草稿不能改变当前结果的导出、全选和批量操作范围。
    filterList: String(filters.listIDs[0] ?? ''),
    filterStatus: filters.status || '',
    filterSubscription: filters.subStatus || '',
    filterSearch: filters.search || '',
    query: filters.query || '',
    get filtersChanged() {
      return this.filterList !== String(filters.listIDs[0] ?? '')
        || this.filterStatus !== (filters.status || '')
        || this.filterSubscription !== (filters.subStatus || '')
        || this.filterSearch !== (filters.search || '')
        || this.query !== (filters.query || '');
    },
    isSqlOpen: false,
    get advanced() {
      return this.query.trim() !== '';
    },

    form: sub ? makeFormFromSub(sub) : makeForm(),

    subscriptions: sub && Array.isArray(sub.lists) ? sub.lists : [],

    // Manage-lists box state (subscriber edit page).
    manage: {
      action: 'add', lists: [], preconfirm: false,
    },

    // Bulk manage-lists dialog state.
    bulk: {
      action: 'add', lists: [], preconfirm: false, allSelected: false, selected: [],
    },

    // ===============
    // New / edit form.
    async onSubmitNew() {
      const payload = this._payload();
      if (!payload) {
        return;
      }
      const data = await api('subscribers.save', '/subscribers', 'POST', payload);
      u.redirect(`${urls.admin}/subscribers`, { message: i18n.ts('globals.messages.created', { name: data.email }) });
    },

    async onSubmitUpdate() {
      // PATCH the profile. Subscriptions (lists) are managed separately via the manage-lists dialog.
      const attribs = this._validateAttribs(this.form.strAttribs);
      if (attribs === null) {
        return;
      }
      const data = await api('subscribers.save', `/subscribers/${this.form.id}`, 'PATCH', {
        email: this.form.email,
        name: this.form.name,
        status: this.form.status,
        attribs,
      });

      u.reload({ message: i18n.ts('globals.messages.updated', { name: data.email }) });
    },

    onOpenManage() {
      this.manage = { action: 'add', lists: [], preconfirm: false };
      this.$refs.manageDialog.showModal();
    },

    // Apply the manage-lists action (add / remove / unsubscribe) to the subscriber for
    // the picked lists.
    async onManageLists() {
      const lists = this.manage.lists.map((l) => l.id);
      if (lists.length === 0) {
        return;
      }

      const data = {
        ids: [this.form.id],
        action: this.manage.action,
        target_list_ids: lists,
      };
      if (this.manage.preconfirm) {
        data.status = 'confirmed';
      }

      await api('subscribers', '/subscribers/lists', 'PUT', data);
      u.reload({ message: i18n.t('subscribers.listChangeApplied') });
    },

    async onDeleteSubscriber(id, email) {
      if (!(await u.confirm(i18n.tc('subscribers.confirmDelete', 1)))) {
        return;
      }

      await api('subscribers', `/subscribers/${id}`, 'DELETE');
      u.reload({ message: i18n.ts('globals.messages.deleted', { name: email }) });
    },

    async onSendOptin() {
      if (!this.hasOptinSub) {
        return;
      }
      if (!(await u.confirm())) {
        return;
      }

      await api('subscribers', `/subscribers/${this.form.id}/optin`, 'POST');
      u.toast(i18n.t('subscribers.sentOptinConfirm'), 'success');
    },

    // ===============
    // Per-subscription actions in the Subscriptions tab.
    async _manageSub(action, listID, status) {
      if (!(await u.confirm())) {
        return;
      }

      await api('subscribers', '/subscribers/lists', 'PUT', {
        ids: [this.form.id],
        action,
        target_list_ids: [listID],
        status: status || '',
      });

      u.reload({ message: i18n.t('subscribers.listChangeApplied') });
    },

    onConfirmSub(id) {
      return this._manageSub('add', id, 'confirmed');
    },

    onResubscribe(id) {
      return this._manageSub('add', id, 'unconfirmed');
    },

    onUnsubscribe(id) {
      return this._manageSub('unsubscribe', id);
    },

    onDeleteSub(id) {
      return this._manageSub('remove', id);
    },

    // ===============
    // List selector helpers.
    get hasOptinList() {
      return this.form.lists.some((l) => l.optin === 'double');
    },

    get manageHasOptinList() {
      return this.manage.lists.some((l) => l.optin === 'double');
    },

    get hasOptinSub() {
      return this.subscriptions.some((l) => l.optin === 'double');
    },

    get bulkHasOptinList() {
      return this.bulk.lists.some((l) => l.optin === 'double');
    },

    // ===============
    // Bulk actions.
    exportIDs: [],
    exportScope: 'all',
    exportFormat: 'basic',
    exportTags: false,
    exportSpecific: false,
    exportLists: [],
    get invalidExportLists() {
      return this.exportFormat === 'subscriptions' && this.exportSpecific &&
        (!this.exportLists.length || this.exportLists.some((list) => !Number.isInteger(list.id)));
    },
    openExport() {
      if (this.filtersChanged) return;
      this.exportScope = this.exportIDs.length ? 'selected' : 'all';
      this.exportFormat = 'basic';
      this.exportTags = false;
      this.exportSpecific = false;
      this.exportLists = [];
      this.$refs.exportDialog.showModal();
    },

    onExport() {
      if (this.filtersChanged || this.invalidExportLists || (this.exportScope === 'selected' && !this.exportIDs.length)) return;
      const { search, query, listIDs, status, subStatus } = this.subscriberFilters;
      const q = new URLSearchParams();
      if (search) q.set('search', search);
      if (query) q.set('query', query);
      const ids = !listIDs.length && this.exportFormat === 'subscriptions' && this.exportSpecific
        ? this.exportLists.map((l) => l.id) : listIDs;
      for (const id of ids) q.append('list_id', id);
      if (status) q.set('status', status);
      if (subStatus) q.set('subscription_status', subStatus);
      if (this.exportScope === 'selected') {
        for (const id of this.exportIDs) q.append('id', id);
      }
      if (this.exportFormat === 'subscriptions') q.set('format', 'subscriptions');
      if (this.exportTags) q.set('include_tags', 'true');
      this.$refs.exportDialog.close();
      window.location.href = this.$refs.exportDialog.dataset.url + `?${q}`;
    },

    async onDeleteSelected(allSelected, selected, total) {
      const num = allSelected ? total : selected.length;
      if (!(await u.confirm(i18n.tc('subscribers.confirmDelete', num)))) {
        return;
      }

      if (!allSelected) {
        const q = new URLSearchParams();
        selected.forEach((id) => q.append('id', id));
        await api('subscribers', `/subscribers?${q.toString()}`, 'DELETE');
      } else {
        await api('subscribers', '/subscribers/query/delete', 'POST', this._queryBody());
      }

      u.reload({ message: i18n.tc('subscribers.subscribersDeleted', num) });
    },

    async onBlocklistSelected(allSelected, selected, total) {
      const num = allSelected ? total : selected.length;
      if (!(await u.confirm(i18n.tc('subscribers.confirmBlocklist', num)))) {
        return;
      }

      if (!allSelected) {
        await api('subscribers', '/subscribers/blocklist', 'PUT', { ids: selected.map(Number) });
      } else {
        await api('subscribers', '/subscribers/query/blocklist', 'PUT', this._queryBody());
      }

      u.reload();
    },

    onOpenManageLists(allSelected, selected) {
      this.bulk = {
        action: 'add',
        lists: [],
        preconfirm: false,
        allSelected,
        selected: selected.map(Number),
      };
      this.$refs.listDialog.showModal();
    },

    async onSubmitManageLists() {
      const lists = this.bulk.lists.map((l) => l.id);
      if (lists.length === 0) {
        return;
      }

      const data = { action: this.bulk.action, target_list_ids: lists };
      if (this.bulk.preconfirm) {
        data.status = 'confirmed';
      }

      if (!this.bulk.allSelected) {
        data.ids = this.bulk.selected;
        await api('subscribers', '/subscribers/lists', 'PUT', data);
      } else {
        Object.assign(data, this._queryBody());
        await api('subscribers', '/subscribers/query/lists', 'PUT', data);
      }

      this.$refs.listDialog.close();
      u.reload({ message: i18n.t('subscribers.listChangeApplied') });
    },

    // ===============
    // Activity tab.
    async onClearActivity(type) {
      if (!(await u.confirm())) {
        return;
      }

      await api('subscribers', `/subscribers/${this.form.id}/activity/${type}`, 'DELETE');
      u.reload({ message: i18n.t('globals.messages.done') });
    },

    // ===============
    // Bounces tab.
    async onDeleteBounces() {
      if (!(await u.confirm())) {
        return;
      }
      await api('subscribers', `/subscribers/${this.form.id}/bounces`, 'DELETE');
      u.reload({ message: i18n.t('globals.messages.done') });
    },

    // ===============
    // Private functions.
    // Body for the "by query" bulk endpoints.
    _queryBody() {
      const search = this.subscriberFilters.search || '';
      const query = this.subscriberFilters.query || '';
      return {
        all: query.trim() === '' && search.trim() === '',
        search,
        query,
        list_ids: this.subscriberFilters.listIDs,
        subscription_status: this.subscriberFilters.subStatus || null,
        subscriber_status: this.subscriberFilters.status || '',
      };
    },

    _payload() {
      const attribs = this._validateAttribs(this.form.strAttribs);
      if (attribs === null) {
        return null;
      }

      return {
        email: this.form.email,
        name: this.form.name,
        status: this.form.status,
        attribs,
        preconfirm_subscriptions: this.form.preconfirm,
        lists: this.form.lists.map((l) => l.id),
      };
    },

    _validateAttribs(str) {
      if (!str || !str.trim()) {
        return {};
      }
      try {
        const a = JSON.parse(str);
        if (Array.isArray(a)) {
          u.toast(i18n.t('subscribers.invalidJSON'), 'danger');
          return null;
        }
        return a;
      } catch (e) {
        u.toast(`${i18n.t('subscribers.invalidJSON')}: ${e.toString()}`, 'danger');
        return null;
      }
    },
  };
}

document.addEventListener('alpine:init', () => {
  Alpine.data('subscribersView', component);
  Alpine.data('subscriberTags', subscriberTags);
}, { once: true });

const charts = window._subscriberCharts || {};
lineChart('chart-subscriber-views', charts.campaign_views);
lineChart('chart-subscriber-clicks', charts.link_clicks);
