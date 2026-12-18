export function subscriberTags(base, id) {
  return {
    tags: [],
    suggestions: [],
    draft: '',
    busy: false,
    ready: false,
    error: '',

    init() {
      return this.change();
    },

    filterURL(tag) {
      return `${base}/segments?tag=${encodeURIComponent(tag)}`;
    },

    async change(action, tag) {
      if (this.busy || (action && !this.ready)) return;
      this.busy = true;
      this.error = '';
      try {
        const opts = { redirect: 'error' };
        if (action) {
          opts.method = 'POST';
          opts.headers = { 'Content-Type': 'application/json', 'X-Subscriber-Tags': '1' };
          opts.body = JSON.stringify({ action, tag });
        }
        const resp = await fetch(`${base}/${id}/tags`, opts);
        if (!resp.ok) {
          this.error = ({ 400: 'invalid', 409: 'limit' })[resp.status] || 'error';
          return;
        }
        const { data } = await resp.json();
        if (!Array.isArray(data?.tags) || !Array.isArray(data.suggestions)) {
          this.error = 'error';
          return;
        }
        this.tags = data.tags;
        this.suggestions = data.suggestions;
        this.ready = true;
        if (action === 'add') this.draft = '';
      } catch {
        this.error = 'error';
      } finally {
        this.busy = false;
      }
    },
  };
}
