(function () {
  'use strict';
  var root = document.querySelector('[data-test-script]');
  if (!root) return;
  var selectedID = root.getAttribute('data-test-script');
  var selected = null;
  var capabilities = {};
  var observed = false;
  var labels = { supported:'可用', unsupported:'未检测到', restricted:'调用受限', https_required:'需 HTTPS 再测' };
  function byID(id) { return document.getElementById(id); }
  function text(node, value) { if (node) node.textContent = value; }
  if (/(?:^|[?&])deleted=1(?:&|$)/.test(location.search)) text(byID('library-action-status'), '库文件已移入回收站。设备上的副本请在 Via 中卸载。');
  var deleteForms = document.querySelectorAll('[data-delete-library]');
  for (var d=0; d<deleteForms.length; d++) deleteForms[d].addEventListener('submit', function (event) {
    if (!window.confirm('将“' + this.getAttribute('data-delete-library') + '”的库文件移入回收站？\n设备上已安装的副本不会卸载，需要在 Via 设置 → 脚本中删除。')) event.preventDefault();
  });
  function xhr(method, url, body, done) {
    var request = new XMLHttpRequest();
    var finished = false;
    function finish(status, result) { if (!finished) { finished=true; done(status,result); } }
    request.open(method, url, true); request.timeout = 15000;
    if (body) request.setRequestHeader('Content-Type', 'application/json; charset=utf-8');
    request.onreadystatechange = function () { if (request.readyState === 4) finish(request.status, request.responseText); };
    request.onerror = function () { finish(0, '网络请求失败'); };
    request.ontimeout = function () { finish(0, '请求超时'); };
    request.send(body || null);
  }
  function preference(key, fallback) { try { return localStorage.getItem('reader_scripts_' + key) || fallback; } catch (_) { return fallback; } }
  function remember() {
    try { localStorage.setItem('reader_scripts_device', byID('device-name').value); localStorage.setItem('reader_scripts_role', byID('device-role').value); localStorage.setItem('reader_scripts_webview', byID('webview-version').value); } catch (_) {}
    var link = byID('diagnostic-link'); if (link) link.href = '/__diag/?role=' + encodeURIComponent(byID('device-role').value);
  }
  byID('device-name').value = preference('device', '');
  byID('device-role').value = preference('role', 'reader_via');
  byID('webview-version').value = preference('webview', '');
  var inputs = [byID('device-name'), byID('device-role'), byID('webview-version')];
  for (var i=0; i<inputs.length; i++) inputs[i].addEventListener('change', remember);
  remember();
  var links = document.querySelectorAll('[data-source]');
  for (i=0; i<links.length; i++) { links[i].value = location.protocol + '//' + location.host + links[i].getAttribute('data-source'); links[i].addEventListener('click', function () { this.select(); }); }
  var install = document.querySelectorAll('[data-install]');
  for (i=0; i<install.length; i++) install[i].addEventListener('click', function () {
    remember();
    text(byID('install-status'), '已打开安装链接。请在 Via 的确认框完成安装，再返回测试；若只显示源码，可在 Via 脚本设置中用此链接导入。');
    try { localStorage.setItem('reader_scripts_last_install', this.getAttribute('data-install')); } catch (_) {}
    // Leave navigation to the browser's native .user.js installer.
  });
  function filter() {
    var category = byID('category-filter').value;
    var query = byID('script-search').value.toLowerCase();
    var items = document.querySelectorAll('.script-item, .script-overview tbody tr');
    for (var n=0; n<items.length; n++) items[n].hidden = !!((category && items[n].getAttribute('data-category') !== category) || items[n].getAttribute('data-search').toLowerCase().indexOf(query) === -1);
  }
  if (byID('category-filter')) { byID('category-filter').addEventListener('change',filter); byID('script-search').addEventListener('input',filter); }
  function checkCapabilities() {
    function available(value) { return value ? 'supported' : 'unsupported'; }
    capabilities = { json:available(window.JSON), promise:available(window.Promise), fetch:available(window.fetch), mutationObserver:available(window.MutationObserver), resizeObserver:available(window.ResizeObserver), svg:available(document.createElementNS), cssGrid:'unsupported', cssVariables:'unsupported', storage:'restricted', clipboard:'unsupported', webCrypto:'unsupported' };
    if (window.CSS && typeof CSS.supports === 'function') { capabilities.cssGrid=available(CSS.supports('display','grid')); capabilities.cssVariables=available(CSS.supports('--reader-probe','1')); }
    var key = 'reader_probe_' + new Date().getTime();
    try { localStorage.setItem(key,'1'); capabilities.storage=available(localStorage.getItem(key)==='1'); localStorage.removeItem(key); } catch (_) {}
    capabilities.clipboard = available(navigator.clipboard);
    capabilities.viaAddon = available(window.via && typeof window.via.addon === 'function');
    capabilities.webCrypto = available(window.crypto && crypto.subtle);
    if (window.isSecureContext === false) { capabilities.clipboard='https_required'; capabilities.webCrypto='https_required'; }
    var list=byID('capability-list'); if (!list) return;
    list.textContent='';
    for (var name in capabilities) if (Object.prototype.hasOwnProperty.call(capabilities,name)) { var title=document.createElement('dt'); title.textContent=name; var value=document.createElement('dd'); value.textContent=labels[capabilities[name]]; list.appendChild(title); list.appendChild(value); }
  }
  function checkScript() {
    observed=false;
    var message='此脚本没有通用可见标志，请根据实际操作选择结论。';
    if (selectedID==='reader-probe') { observed=document.documentElement.getAttribute('data-reader-script-probe')==='1.0.0'; message=observed ? '已检测到 Via 注入测试标志 1.0.0。' : '尚未检测到注入标志。请确认已安装并启用，然后刷新。'; }
    else if (selected && selected.Filename==='page_cut_blank.js') { observed=!!(byID('eink-md-buttons') && byID('eink-md-controls')); message=observed ? '已检测到阅读按钮，请实际验证翻页和字号调整。' : '未观察到阅读按钮。请确认启用、适用网址和刷新；这不等同未安装。'; }
    else if (selected && selected.Filename==='page_reading_progress_bar.js') { observed=!!byID('reading-progress-bar'); message=observed ? '已检测到进度条，请滚动长文确认它会变化。' : '未观察到进度条，请确认启用并刷新。'; }
    text(byID('script-observation'),message); checkCapabilities();
  }
  function history() {
    xhr('GET','/__scripts/reports',null,function(status,body) {
      var node=byID('history-list'); node.textContent='';
      if (status!==200) { node.textContent='记录读取失败，请稍后重试。'; return; }
      var data; try { data=JSON.parse(body); } catch (_) { node.textContent='记录格式异常。'; return; }
      var reports=data.reports || [];
      var shown=0;
      for (var n=0; n<reports.length && shown<20; n++) {
        var report=reports[n]; if (selectedID && report.scriptId!==selectedID) continue;
        var item=document.createElement('div'); item.className='result-item';
        var title=document.createElement('strong'); title.textContent=report.device+' · '+report.scriptName+' '+report.scriptVersion;
        var detail=document.createElement('p'); detail.textContent=({passed:'正常',failed:'异常',limited:'条件受限',untested:'未完成'})[report.status]+' · '+new Date(report.receivedAt).toLocaleString();
        item.appendChild(title); item.appendChild(detail);
        if (report.note) { var note=document.createElement('p'); note.textContent=report.note; item.appendChild(note); }
        node.appendChild(item); shown++;
      }
      if (!shown) node.textContent='暂无对应测试记录。完成测试后可在此查看。';
    });
  }
  byID('refresh-history').addEventListener('click',history); history();
  if (selectedID) {
    xhr('GET','/__scripts/manifest.json',null,function(status,body) {
      if (status!==200) { text(byID('script-observation'),'脚本信息读取失败。'); return; }
      var data; try { data=JSON.parse(body); } catch (_) { return; }
      for (var n=0; n<data.scripts.length; n++) if (data.scripts[n].ID===selectedID) selected=data.scripts[n];
      checkScript();
    });
    byID('recheck-script').addEventListener('click',checkScript);
    byID('reload-test').addEventListener('click',function(){ remember(); location.reload(); });
    byID('script-result-form').addEventListener('submit',function(event) {
      event.preventDefault(); remember();
      if (!selected) { text(byID('save-status'),'脚本信息尚未读取，请重试。'); return; }
      if (!byID('device-name').value.replace(/^\s+|\s+$/g,'')) { text(byID('save-status'),'请先填写设备名称。'); byID('device-name').focus(); return; }
      if (!byID('test-result').value) { text(byID('save-status'),'请选择实际测试结论。'); return; }
      var payload={csrf:byID('script-csrf').value,report:{scriptId:selected.ID,scriptSHA256:selected.SHA256,device:byID('device-name').value,role:byID('device-role').value,webView:byID('webview-version').value,userAgent:(navigator.userAgent || '').slice(0,1024),status:byID('test-result').value,note:byID('test-note').value,capabilities:capabilities,observed:observed}};
      var button=this.querySelector('button[type=submit]'); button.disabled=true;
      text(byID('save-status'),'正在保存……');
      xhr('POST','/__scripts/reports',JSON.stringify(payload),function(status,body) { button.disabled=false; if(status===201){text(byID('save-status'),'已保存。');history();}else{text(byID('save-status'),body || '保存失败，请重试。');} });
    });
  }
})();
