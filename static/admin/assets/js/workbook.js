// 仅导出服务端提供的行号和本地化原因，不拼入工作表内容。
export function issuesCSV(issues, rowLabel, reasonLabel) {
  const quote = (value) => {
    const text = String(value).replaceAll('"', '""');
    return `"${/^\s*[=+@-]/.test(text) ? "'" : ''}${text}"`;
  };
  return '\uFEFF' + [[rowLabel, reasonLabel], ...issues.map(({ row, reason }) => [row, reason])]
    .map((row) => row.map(quote).join(',')).join('\r\n');
}

export function workbookView(config, lists, selected) {
  let controller;
  return {
    step: 'upload',
    busy: false,
    consent: false,
    quality: false,
    error: '',
    file: null,
    fields: [],
    lists: lists || [],
    selected: (selected || []).map((list) => list.id),
    search: '',
    result: {},

    get filteredLists() {
      const term = this.search.trim().toLowerCase();
      return this.lists.filter((list) => list.name.toLowerCase().includes(term));
    },

    get canCommit() {
      return this.step === 'preview' && this.consent && !!this.result.token && this.result.valid > 0
        && this.quality === !!this.result.quality
        && this.result.targets?.length === this.selected.length;
    },

    get qualityJobURL() {
      const id = this.result.quality_job_id;
      return this.step === 'done' && /^[1-9]\d*$/.test(id) ? `${config.qualityBase}?job_id=${id}` : '';
    },

    get mapping() {
      return this.fields.map(({ type, key }) => (type === 'attr' ? `attr:${key.trim()}` : type));
    },

    get mappingValid() {
      const seen = new Set();
      for (const field of this.mapping) {
        if (field === 'ignore') continue;
        const name = field.toLowerCase();
        if (seen.has(name)) return false;
        if (field !== 'email' && field !== 'name') {
          if (!/^attr:[\p{L}\p{N}_-]{1,64}$/u.test(field)
            || ['attr:__proto__', 'attr:constructor', 'attr:prototype'].includes(name)) return false;
        }
        seen.add(name);
      }
      return seen.has('email');
    },

    get listsValid() {
      return this.selected.length > 0 && this.selected.length <= 20;
    },

    chooseFile(file) {
      if (this.busy) return;
      this.file = null;
      this.quality = false;
      this.fields = [];
      this.error = '';
      if (!file) return;
      if (!/\.xlsx$/i.test(file.name) || !file.size || file.size > 5 * 1024 * 1024) {
        this.error = config.fileError;
        return;
      }
      this.file = file;
    },

    next() {
      if (!this.busy && this.step === 'mapping' && this.mappingValid) this.step = 'lists';
    },

    back() {
      if (this.busy) return;
      this.error = '';
      this.consent = false;
      this.result = {};
      this.step = { mapping: 'upload', lists: 'mapping', preview: 'lists' }[this.step] || 'upload';
      if (this.step === 'upload') this.chooseFile(null);
    },

    destroy() {
      controller?.abort();
    },

    async request(stage) {
      if (this.busy || !this.file || this.step !== { inspect: 'upload', preview: 'lists', commit: 'preview' }[stage]) return;
      if (stage !== 'inspect' && !(this.mappingValid && this.listsValid)) return;
      const commit = stage === 'commit';
      if (commit && !this.canCommit) return;

      this.busy = true;
      this.error = '';
      controller = new AbortController();
      const { signal } = controller;
      const body = new FormData();
      body.set('file', this.file);
      body.set('params', JSON.stringify({
        stage,
        mapping: this.mapping,
        lists: stage === 'inspect' ? [] : this.selected,
        token: commit ? this.result.token : '',
        confirmed: commit,
        quality: stage !== 'inspect' && this.quality,
      }));
      const fallback = commit ? config.commitError : config.requestError;
      try {
        const response = await fetch(config.base, {
          method: 'POST', mode: 'same-origin', body, signal,
          headers: { Accept: 'application/json', 'X-Workbook-Import': '1' },
        });
        const { data, message } = await response.json();
        if (signal.aborted) return;
        if (!response.ok || !data) {
          this.error = message || fallback;
          return;
        }
        if (stage === 'inspect') {
          this.fields = data.headers.map((header, i) => {
            const target = data.mapping[i] || 'ignore';
            const attr = target.startsWith('attr:');
            return {
              header, type: attr ? 'attr' : target, key: attr ? target.slice(5) : header,
              sample: (data.sample || []).map((row) => row[i]).filter(Boolean).join(' · '),
            };
          });
          this.step = 'mapping';
        } else if (commit) {
          this.result = { ...data, token: '' };
          this.step = 'done';
          this.file = null;
          this.fields = [];
        } else {
          this.result = data;
          this.step = 'preview';
        }
      } catch {
        if (!signal.aborted) this.error = fallback;
      } finally {
        this.busy = false;
        this.consent = false;
        // 提交失败时不重放预检令牌；先重新核对名单和可新增人数。
        if (commit && this.error) {
          this.result = {};
          this.step = 'lists';
        }
      }
    },

    downloadIssues() {
      const csv = issuesCSV(this.result.issues, config.row, config.reason);
      const link = document.createElement('a');
      link.href = URL.createObjectURL(new Blob([csv], { type: 'text/csv;charset=utf-8' }));
      link.download = 'import-issues.csv';
      link.click();
      URL.revokeObjectURL(link.href);
    },
  };
}
