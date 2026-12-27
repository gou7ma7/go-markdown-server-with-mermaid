(function () {
  'use strict';
  function collect() {
    var features = {
      json: !!window.JSON,
      xmlHttpRequest: typeof window.XMLHttpRequest !== 'undefined',
      promise: typeof window.Promise !== 'undefined',
      fetch: typeof window.fetch !== 'undefined',
      url: typeof window.URL !== 'undefined',
      textEncoder: typeof window.TextEncoder !== 'undefined',
      domParser: typeof window.DOMParser !== 'undefined',
      mutationObserver: typeof window.MutationObserver !== 'undefined',
      resizeObserver: typeof window.ResizeObserver !== 'undefined',
      matchMedia: typeof window.matchMedia === 'function',
      requestAnimationFrame: typeof window.requestAnimationFrame === 'function',
      objectFromEntries: typeof Object.fromEntries === 'function',
      promiseAllSettled: !!(window.Promise && typeof window.Promise.allSettled === 'function'),
      structuredClone: typeof window.structuredClone === 'function',
      cryptoSubtle: !!(window.crypto && window.crypto.subtle),
      cssSupports: !!(window.CSS && typeof window.CSS.supports === 'function'),
      documentFonts: !!document.fonts,
      elementReplaceWith: !!(window.Element && Element.prototype && typeof Element.prototype.replaceWith === 'function'),
      svg: false,
      cssGrid: false,
      cssVariables: false,
      viaAddon: !!(window.via && typeof window.via.addon === 'function')
    };
    try { features.svg = !!(document.createElementNS && document.createElementNS('http://www.w3.org/2000/svg', 'svg')); } catch (_) {}
    if (features.cssSupports) {
      features.cssGrid = CSS.supports('display', 'grid');
      features.cssVariables = CSS.supports('--reader-probe', '1');
    }
    var storage = 'restricted';
    var key = 'reader_capability_probe_' + new Date().getTime();
    try {
      localStorage.setItem(key, '1');
      storage = localStorage.getItem(key) === '1' ? 'supported' : 'restricted';
      localStorage.removeItem(key);
    } catch (_) {}
    return {
      features: features,
      storage: storage,
      clipboard: window.isSecureContext === false ? 'https_required' : (navigator.clipboard ? 'supported' : 'unsupported'),
      webCrypto: window.isSecureContext === false ? 'https_required' : (features.cryptoSubtle ? 'supported' : 'unsupported')
    };
  }
  window.ReaderCapabilities = { collect: collect };
})();
