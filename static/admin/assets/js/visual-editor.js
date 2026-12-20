// <visual-editor> is a WebComponent wrapping the self-hosted email-builder UMD
// (loaded on demand into an iframe).
class VisualEditor extends HTMLElement {
  constructor() {
    super();
    this.iframe = null;
    this._ready = false;
    this._pending = undefined;
    this._onMessage = this._onMessage.bind(this);
  }

  connectedCallback() {
    const ta = this.querySelector('textarea');
    const initial = ta ? ta.value : (this.getAttribute('source') || '');
    if (ta) {
      ta.hidden = true;
    }

    // Initial hydration must not emit an edit or replace saved HTML with a regenerated copy.
    this._initial = null;
    if (initial) {
      try { this._initial = JSON.parse(initial); } catch { this._initial = null; }
    }
    const base = this.getAttribute('base') || '/admin/static/email-builder';
    // 资源缓存有效期为一年，编辑器与父页面必须使用同一个构建版本。
    const bundle = new URL(`${base}/email-builder.umd.js`, document.baseURI);
    bundle.searchParams.set('v', this.dataset.version);
    const script = bundle.href.replace(/&/g, '&amp;').replace(/"/g, '&quot;');

    const iframe = document.createElement('iframe');
    iframe.id = 'visual-editor';
    iframe.className = 'visual-editor';
    iframe.title = window._LM_I18N['builder.title'];

    iframe.setAttribute('sandbox', 'allow-scripts allow-downloads allow-forms');
    this.iframe = iframe;
    this._ready = false;
    window.addEventListener('message', this._onMessage, false);
    iframe.srcdoc = `<!DOCTYPE html><html><head><style>
        body { margin: 0; padding: 0; }
        #visual-editor-container { width: 100%; height: 100%; }
      </style></head><body><div id="visual-editor-container"></div>
      <script src="${script}"></script>
      <script>(${visualEditorFrame.toString()})()</script></body></html>`;

    this.appendChild(iframe);
  }

  disconnectedCallback() {
    window.removeEventListener('message', this._onMessage, false);
  }

  render(source) {
    if (!this._ready) {
      this._pending = source;
      return;
    }

    this.iframe.contentWindow.postMessage({ type: 'visualeditor.render', source }, '*');
  }

  insertMedia(url) {
    this.iframe.contentWindow.postMessage({ type: 'visualeditor.insert-media', url }, '*');
  }

  _onMessage(msg) {
    if (!this.iframe || msg.source !== this.iframe.contentWindow) {
      return;
    }
    if (msg.data === 'visualeditor.init') {
      const labels = Object.fromEntries(Object.entries(window._LM_I18N).filter(([key]) => key.startsWith('builder.')));
      this.iframe.contentWindow.postMessage({ type: 'visualeditor.labels', labels, lang: document.documentElement.lang, initial: this._initial }, '*');
    } else if (msg.data === 'visualeditor.ready') {
      this._ready = true;
      if (this._pending) this.render(this._pending);
      this._pending = undefined;
      this.dispatchEvent(new CustomEvent('editor-ready', { bubbles: true }));
    } else if (msg.data === 'visualeditor.select-media') {
      this.dispatchEvent(new CustomEvent('visual-media', { bubbles: true }));
    } else if (msg.data?.type === 'visualeditor.change' && typeof msg.data.source === 'string' && typeof msg.data.body === 'string') {
      this.dispatchEvent(new CustomEvent('editor-change', {
        bubbles: true,
        detail: { source: msg.data.source, body: msg.data.body },
      }));
    }
  }
}

function visualEditorFrame() {
  const editor = window.EmailBuilder;
  const container = document.getElementById('visual-editor-container');
  const ready = new MutationObserver(() => {
    ready.disconnect();
    parent.postMessage('visualeditor.ready', '*');
  });
  ready.observe(container, { childList: true });
  parent.postMessage('visualeditor.init', '*');
  let initialized = false;
  window.addEventListener('message', ({ source, data }) => {
    if (source !== parent || !data) {
      return;
    }
    if (data.type === 'visualeditor.labels' && !initialized) {
      initialized = true;
      document.documentElement.lang = data.lang;
      editor.setLabels(data.labels);
      editor.render(container.id, {
        data: data.initial,
        onChange: (data, body) => {
          // Fix quotes in Go {{ templating }} that email-builder HTML-escapes.
          body = body.replace(/\{\{[^}]*\}\}/g, (m) => m.replace(/&quot;/g, '"'));
          parent.postMessage({ type: 'visualeditor.change', source: JSON.stringify(data), body }, '*');
        },
      });
    } else if (data.type === 'visualeditor.render' && data.source) {
      editor.resetDocument(data.source);
    } else if (data.type === 'visualeditor.insert-media') {
      const input = document.querySelector('.image-url input');
      if (input) {
        const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set;
        setter.call(input, data.url);
        input.dispatchEvent(new Event('input', { bubbles: true }));
      }
    }
  });
}

if (!customElements.get('visual-editor')) {
  customElements.define('visual-editor', VisualEditor);
}
