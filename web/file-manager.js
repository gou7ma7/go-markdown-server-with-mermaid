(function () {
  'use strict';
  var container = document.querySelector('.container[data-can-manage]');
  if (!container) return;
  var canManage = container.getAttribute('data-can-manage') === 'true';
  var refresh = document.querySelector('[data-refresh-form]');
  if (refresh) refresh.addEventListener('submit', function (event) { if (!canManage) { event.preventDefault(); window.location.reload(); } });
  var upload = document.querySelector('[data-upload-toggle]');
  var panel = document.getElementById('file-upload-panel');
  if (upload && panel) upload.addEventListener('click', function (event) {
    if (!canManage) return;
    event.preventDefault();
    panel.hidden = !panel.hidden;
    upload.setAttribute('aria-expanded', panel.hidden ? 'false' : 'true');
  });
  var deletes = document.querySelectorAll('[data-confirm-delete]');
  for (var i = 0; i < deletes.length; i++) deletes[i].addEventListener('submit', function (event) {
    if (!canManage) {
      event.preventDefault();
      window.location.href = '/manage/login?return=' + encodeURIComponent(window.location.pathname);
      return;
    }
    var folder = this.getAttribute('data-folder') === 'true';
    var name = this.getAttribute('data-filename');
    if (!window.confirm('将「' + name + '」' + (folder ? '及其全部内容' : '') + '移入回收站？')) event.preventDefault();
  });
  var uploadForm = document.querySelector('[data-upload-form]');
  if (uploadForm) uploadForm.addEventListener('submit', function (event) {
    var conflict = this.querySelector('[name=conflict]');
    if (conflict && conflict.value === 'replace' && !window.confirm('同名文件将被替换，原文件会移入回收站。继续上传？')) event.preventDefault();
  });
  var copy = document.querySelector('[data-copy-link]');
  if (copy) copy.addEventListener('click', function () {
    var link = window.location.origin + window.location.pathname;
    var field = document.querySelector('.share-link');
    function fallback() { field.hidden = false; field.value = link; field.focus(); field.select(); }
    if (navigator.clipboard && window.isSecureContext) navigator.clipboard.writeText(link).then(function () { copy.textContent = '链接已复制'; }, fallback);
    else fallback();
  });
})();
