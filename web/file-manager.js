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
  var compressing = false;
  if (uploadForm) {
    var fileInput = uploadForm.querySelector('input[type=file]');
    var hint = document.createElement('span');
    hint.setAttribute('role', 'status');
    if (fileInput) {
      fileInput.parentNode.appendChild(hint);
      fileInput.addEventListener('change', function () {
        hint.textContent = '';
        var file = this.files && this.files[0];
        if (!file) return;
        var isImage = /\.(png|jpe?g|webp|gif|bmp)$/i.test(file.name);
        var limit = isImage ? 512 * 1024 : 2 * 1024 * 1024;
        if (file.size <= limit) return;
        if (!isImage || !/\.(png|jpe?g|webp)$/i.test(file.name) || file.size > 10 * 1024 * 1024 || typeof DataTransfer === 'undefined') {
          fileInput.value = ''; hint.textContent = '请先压缩文件：文本 ≤ 2 MB，图片 ≤ 512 KB。'; return;
        }
        compressing = true; fileInput.disabled = true; hint.textContent = '正在本地压缩图片…';
        var image = new Image();
        var objectURL = URL.createObjectURL(file);
        function fail() { compressing = false; fileInput.disabled = false; fileInput.value = ''; hint.textContent = '无法压缩至 512 KB，请先用图片工具缩小后上传。'; }
        image.onerror = function () { URL.revokeObjectURL(objectURL); fail(); };
        image.onload = function () {
          URL.revokeObjectURL(objectURL);
          if (image.width * image.height > 16000000) { fail(); return; }
          var scale = Math.min(1, 1600 / Math.max(image.width, image.height));
          var canvas = document.createElement('canvas');
          var type = /\.png$/i.test(file.name) ? 'image/png' : (/\.webp$/i.test(file.name) ? 'image/webp' : 'image/jpeg');
          function attempt(round) {
            canvas.width = Math.max(1, Math.round(image.width * scale));
            canvas.height = Math.max(1, Math.round(image.height * scale));
            canvas.getContext('2d').drawImage(image, 0, 0, canvas.width, canvas.height);
            canvas.toBlob(function (blob) {
              if (!blob || blob.type !== type) { fail(); return; }
              if (blob.size > 512 * 1024) {
                if (round >= 6) { fail(); return; }
                scale *= 0.75; attempt(round + 1); return;
              }
              try {
                var transfer = new DataTransfer();
                transfer.items.add(new File([blob], file.name, {type: type, lastModified: file.lastModified}));
                fileInput.files = transfer.files;
                hint.textContent = '已在浏览器压缩至 ' + Math.ceil(blob.size / 1024) + ' KB；文件名保持不变。';
                compressing = false;
                fileInput.disabled = false;
              } catch (err) { fail(); }
            }, type, 0.8);
          }
          attempt(0);
        };
        image.src = objectURL;
      });
    }
  }
  if (uploadForm) uploadForm.addEventListener('submit', function (event) {
    if (compressing) { event.preventDefault(); return; }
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
