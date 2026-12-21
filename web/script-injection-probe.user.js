// ==UserScript==
// @name 阅读器脚本注入测试
// @name:zh-CN 阅读器脚本注入测试
// @version 1.0.0
// @description 仅在阅读器脚本库和诊断页设置可见的注入标志，用于确认 Via 已启用脚本。
// @match http://192.168.31.214:8090/*
// @match https://d3ln4g7gmo9cig.cloudfront.net/*
// @grant none
// @run-at document-end
// ==/UserScript==
(function () {
  'use strict';
  if (window.top !== window.self) return;
  if (location.pathname.indexOf('/__scripts/') !== 0 && location.pathname.indexOf('/__diag/') !== 0) return;
  function mark() {
    if (!document.documentElement) { setTimeout(mark, 100); return; }
    document.documentElement.setAttribute('data-reader-script-probe', '1.0.0');
  }
  mark();
})();
