const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const source = name => fs.readFileSync(path.join(__dirname, name), 'utf8');

function browser(options = {}) {
  let now = 0, serial = 0, renderCalls = 0;
  const timers = new Map(), requests = [], reports = [], elements = new Map();
  const schedule = (callback, delay = 0) => {
    const id = ++serial;
    timers.set(id, { at: now + delay, callback });
    return id;
  };
  class Element {
    constructor(tag = 'div') {
      this.tag = tag; this.children = []; this.className = ''; this.innerHTML = '';
      this.textContent = ''; this.attributes = {}; this.parentElement = null;
      this.classList = { add: name => { this.className += ' ' + name; } };
    }
    setAttribute(name, value) { this.attributes[name] = value; }
    getAttribute(name) { return this.attributes[name] || ''; }
    getBoundingClientRect() { return { width: 300, height: 100 }; }
    getBBox() { return this.getBoundingClientRect(); }
    replaceWith(next) {
      next.parentElement = this.parentElement;
      this.parentElement.children = this.parentElement.children.map(item => item === this ? next : item);
    }
    getElementsByTagName(tag) {
      let found = this.children.flatMap(child => [ ...(child.tag === tag ? [child] : []), ...child.getElementsByTagName(tag) ]);
      if (tag === 'svg' && this.innerHTML.includes('<svg')) found.push(new Element('svg'));
      if (tag === 'span' && !found.length) { this.span ||= new Element('span'); found.push(this.span); }
      return found;
    }
    getElementsByClassName(name) { return this.innerHTML.includes('class="' + name + '"') ? [new Element()] : []; }
    querySelectorAll(selector) {
      if (selector === '.katex') return [get('katex-inline-probe'), get('katex-display-probe')].flatMap(e => e.getElementsByClassName('katex'));
      return [];
    }
    appendChild(element) {
      this.children.push(element); element.parentElement = this;
      if (element.tag === 'script' || element.tag === 'link') load(element);
    }
  }
  const get = id => { if (!elements.has(id)) elements.set(id, new Element()); return elements.get(id); };
  const wrapper = get('production-probe-wrapper');
  for (const [id, text] of [['production-flowchart-probe', 'flowchart TD\nA-->B'], ['production-sequence-probe', 'sequenceDiagram\nA->>B: hello']]) {
    const container = get(id), pre = new Element('pre'), code = new Element('code');
    code.textContent = text; code.parentElement = pre; pre.children = [code];
    pre.parentElement = container; container.children = [pre]; wrapper.children.push(container);
  }
  const head = new Element('head'), main = new Element('main');
  const document = {
    readyState: 'complete', visibilityState: 'visible', body: new Element('body'),
    documentElement: new Element(), head, fonts: { status: 'loaded' },
    getElementById: get, createElement: tag => new Element(tag), createElementNS: (_, tag) => new Element(tag),
    getElementsByTagName: tag => tag === 'head' ? [head] : [],
    querySelector: selector => selector === 'main' ? main : null,
    querySelectorAll: selector => selector === 'pre > code.language-mermaid' ? wrapper.getElementsByTagName('pre').map(p => p.children[0]) : [],
    addEventListener() {}, dispatchEvent() {}
  };
  const library = () => ({
    initialize() { renderCalls++; }, parse: () => Promise.resolve(true),
    render: () => Promise.resolve({ svg: '<svg><path></path><text>OK</text></svg>' })
  });
  const katexRenderer = () => {
    renderCalls++;
    get('katex-inline-probe').innerHTML = '<span class="katex"></span>';
    get('katex-display-probe').innerHTML = '<span class="katex"></span>';
  };
  const context = vm.createContext({
    document, console, Promise, structuredClone, navigator: { userAgent: 'test', onLine: true },
    location: { protocol: 'https:', search: '' }, isSecureContext: true,
    setTimeout: schedule, clearTimeout: id => timers.delete(id),
    Date: class extends Date { constructor(...args) { super(...(args.length ? args : [now])); } static now() { return now; } },
    ReaderCapabilities: { collect: () => ({ features: {}, storage: 'supported', clipboard: 'supported', webCrypto: 'supported' }) },
    matchMedia: () => ({ matches: false }), addEventListener() {},
    CustomEvent: class { constructor(type) { this.type = type; } }
  });
  context.window = context;
  const metadata = {
    mermaidPath: '/assets/mermaid-11.16.0.min.js', legacyMermaidPath: '/assets/mermaid-10.9.6.min.js',
    modernSyntaxProbePath: '/assets/mermaid-modern-syntax-probe-v1.js?v=test', loaderPath: '/assets/mermaid-loader-v1.js?v=test',
    initPath: '/assets/mermaid-init-v2.js?v=test', katexPath: '/assets/katex-0.16.47/katex.min.js',
    katexAutoRenderPath: '/assets/katex-0.16.47/contrib/auto-render.min.js', katexStylePath: '/assets/katex-0.16.47/katex.min.css',
    katexReaderStylePath: '/assets/katex-reader-v1.css?v=test', katexInitPath: '/assets/katex-init-v1.js?v=test'
  };
  function load(element) {
    const url = element.src || element.href;
    requests.push(url);
    let delay = 1;
    if (options.slow && url === metadata.mermaidPath) delay = 90000;
    if (options.slow && url === metadata.initPath) delay = 85000;
    if ((options.hung && url === metadata.mermaidPath) || (options.resourceHang && url.startsWith("/assets/"))) return;
    schedule(() => {
      if (options.mermaidFailure && url === metadata.mermaidPath) { element.onerror(); return; }
      if (url.includes('/probe-es')) context['__diagProbeES' + url.match(/probe-es(\d+)/)[1]] = true;
      else if (url.includes('/probe-module')) context.__diagProbeModule = true;
      else if (url === metadata.mermaidPath) context.mermaid = library();
      else if (url === metadata.modernSyntaxProbePath) context.__mermaidModernSyntax = true;
      else if (url === metadata.loaderPath) vm.runInContext(source('mermaid-loader.js'), context);
      else if (url === metadata.initPath) vm.runInContext(source('mermaid-init.js'), context);
      else if (url === metadata.katexPath) context.katex = { version: 'test' };
      else if (url === metadata.katexAutoRenderPath) context.renderMathInElement = katexRenderer;
      else if (url === metadata.katexInitPath) vm.runInContext(source('katex-init.js'), context);
      element.onload();
    }, delay);
  }
  context.XMLHttpRequest = class {
    open(method, url) { this.method = method; this.url = url; }
    setRequestHeader() {}
    getResponseHeader() { return ''; }
    send(body) {
      schedule(() => {
        this.status = this.method === 'POST' ? 202 : 200;
        this.responseText = this.url === '/__diag/meta.json' ? JSON.stringify(metadata) : '{}';
        if (this.method === 'POST') reports.push(JSON.parse(body));
        this.readyState = 4; this.onreadystatechange();
      }, 1);
    }
  };
  async function until(deadline) {
    let iterations = 0;
    while (timers.size && iterations++ < 20000) {
      const [id, task] = [...timers].sort((a, b) => a[1].at - b[1].at)[0];
      if (task.at > deadline) break;
      now = task.at; timers.delete(id); task.callback();
      for (let i = 0; i < 8; i++) await Promise.resolve();
    }
    assert(iterations < 20000, 'timers must settle');
    now = Math.max(now, deadline);
  }
  return { context, reports, requests, get, until, library, katexRenderer, renderCalls: () => renderCalls,
    start: () => vm.runInContext(source('diagnostic-bootstrap.js'), context) };
}

(async () => {
  const slow = browser({ slow: true }); slow.start();
  await slow.until(150000);
  assert.equal(slow.context.__mermaidDiagnosticReport.resources.renderingStarted, undefined);
  assert.equal(slow.context.__readerDiagnosticDownloadsComplete, false);
  assert.equal(slow.renderCalls(), 0, 'initializers must defer rendering during downloads');
  assert(!slow.reports.some(r => r.phase === 'final'), 'download time must not trigger rendering deadline');
  await slow.until(250000);
  const complete = slow.reports.find(r => r.phase === 'final');
  assert(complete, 'final report must be produced');
  assert.equal(complete.resources.downloadComplete, true);
  assert(complete.resources.durationMs > 120000);
  assert(complete.environment.renderDurationMs < 120000);
  assert.equal(complete.katex.reason, 'complete');
  assert.equal(complete.mermaid.productionProbe.reason, 'complete');
  assert.equal(slow.requests.filter(p => p === '/assets/mermaid-11.16.0.min.js').length, 1, 'prepared Mermaid bundle must be reused');

  const failed = browser({ mermaidFailure: true }); failed.start(); await failed.until(250000);
  const partial = failed.reports.find(r => r.phase === 'final');
  assert(partial);
  assert.equal(partial.resources.downloadComplete, false);
  assert.equal(partial.resources.settled, true);
  assert.equal(partial.katex.reason, 'complete', 'Mermaid download failure must not skip KaTeX');
  assert.equal(partial.mermaid.productionProbe.reason, 'resources_unavailable');

  const hung = browser({ hung: true }); hung.start(); await hung.until(400000);
  const timed = hung.reports.find(r => r.phase === 'final');
  assert(timed, 'never-ending downloads must be bounded');
  assert.equal(timed.resources.downloadComplete, false);
  assert.equal(timed.katex.reason, 'complete');

  const stalled = browser({ resourceHang: true }); stalled.start(); await stalled.until(500000);
  const bounded = stalled.reports.find(r => r.phase === 'final');
  assert(bounded);
  assert(bounded.resources.durationMs >= 300000);
  assert(bounded.errors.some(e => e.kind === 'resource_timeout'));
  assert.equal(bounded.resources.downloadComplete, false);
  assert.equal(bounded.resources.settled, true);

  const normal = browser();
  normal.context.mermaid = normal.library(); normal.context.__mermaidLibraryState = 'ready';
  normal.context.katex = { version: 'test' }; normal.context.renderMathInElement = normal.katexRenderer;
  vm.runInContext(source('mermaid-init.js'), normal.context);
  vm.runInContext(source('katex-init.js'), normal.context);
  for (let i = 0; i < 10; i++) await Promise.resolve();
  assert(normal.renderCalls() > 0, 'ordinary pages must still initialize automatically');
  assert.equal(normal.context.__katexRuntime.state, 'ready');
  console.log('PASS: slow downloads, deferred rendering, bundle reuse, independent KaTeX, bounded downloads, ordinary-page initialization');
})().catch(error => { console.error(error); process.exitCode = 1; });
