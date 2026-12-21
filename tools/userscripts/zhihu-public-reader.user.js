// ==UserScript==
// @name         Zhihu Public Answer Reader
// @name:zh-CN   知乎公开回答阅读（手机／电纸书）
// @namespace    https://github.com/gou7ma7/go-markdown-server-with-mermaid
// @version      1.0.0
// @description Read already-loaded Zhihu answers and articles in a clean, document-scrolling view.
// @description:zh-CN 安装后打开知乎回答或专栏链接，自动整理已加载的正文和图片，支持切回原网页；无需电脑模式，不获取服务器未返回的内容。
// @match        https://www.zhihu.com/*
// @match        https://m.zhihu.com/*
// @match        https://zhuanlan.zhihu.com/*
// @match        http://www.zhihu.com/*
// @match        http://m.zhihu.com/*
// @match        http://zhuanlan.zhihu.com/*
// @run-at       document-end
// @grant        none
// @license      MIT
// ==/UserScript==

(function () {
  'use strict';
  if (window.top !== window.self || !/(^|\.)zhihu\.com$/.test(location.hostname)) return;
  var viewID = 'zh-public-reader-view';
  var controlsID = 'zh-public-reader-controls';
  var styleID = 'zh-public-reader-style';
  var enabled = true;
  var signature = '';
  var lastRoute = '';
  var observer;
  var pending = null;
  var busy = false;
  var current = null;
  var savedOriginalY = 0;
  var routeTimer;

  function byID(id) { return document.getElementById(id); }
  function query(node, selectors) { return node && node.querySelector(selectors); }
  function all(node, selectors) { return node ? node.querySelectorAll(selectors) : []; }
  function compact(value) { return String(value || '').replace(/\s+/g, ' ').replace(/^\s+|\s+$/g, ''); }
  function route() {
    var answer = location.pathname.match(/^\/question\/(\d+)\/answer\/(\d+)\/?$/);
    if (answer) return {kind:'answer', question:answer[1], id:answer[2]};
    var post = location.pathname.match(/^\/p\/(\d+)\/?$/);
    if (post) return {kind:'post', id:post[1]};
    return null;
  }
  function textLength(node) { return compact(node && node.textContent).length; }
  function own(node) {
    return !!(node && (node.id === viewID || node.id === controlsID || node.id === styleID ||
      (node.nodeType === 1 && node.closest && node.closest('#'+viewID+', #'+controlsID))));
  }
  function matchesAnswer(node, id) {
    if (node.getAttribute('data-answer-id') === id) return true;
    try {
      var info = JSON.parse(node.getAttribute('data-zop') || '{}');
      if (info.type === 'answer' && String(info.itemId) === id) return true;
    } catch (_) {}
    var urls = all(node, 'meta[itemprop="url"], a[itemprop="url"]');
    for (var i=0; i<urls.length; i++) {
      var value = urls[i].getAttribute('content') || urls[i].getAttribute('href') || '';
      if (value.split(/[?#]/)[0].replace(/\/$/,'').slice(-('/answer/'+id).length) === '/answer/'+id) return true;
    }
    return false;
  }
  function domEntry(target) {
    var container;
    var content;
    var title;
    if (target.kind === 'answer') {
      var candidates = all(document, '[data-answer-id], [data-zop], .AnswerItem, [itemtype="https://schema.org/Answer"], [itemtype="http://schema.org/Answer"]');
      for (var i=0; i<candidates.length; i++) {
        if (!own(candidates[i]) && matchesAnswer(candidates[i],target.id)) {
          content = query(candidates[i], '.RichContent-inner .RichText, .RichText, .MobileAnswer-content, [itemprop="text"]');
          if (textLength(content) > 0) { container=candidates[i]; break; }
        }
      }
      // A direct answer page with exactly one rich-text body is unambiguous.
      if (!container) {
        var bodies=all(document,'.RichText, .MobileAnswer-content, .AnswerRichText');
        var unique=[];
        for (i=0;i<bodies.length;i++) {
          if (!own(bodies[i]) && textLength(bodies[i]) > 0 && !unique.some(function(n){return n.contains(bodies[i]);})) unique.push(bodies[i]);
        }
        if (unique.length===1) { content=unique[0]; container=content.closest ? content.closest('.AnswerItem, article, [data-zop]') : null; }
      }
      title=query(document,'h1.QuestionHeader-title, .MobileQuestion-title, h1, .QuestionHeader-title');
    } else {
      container=query(document,'article, .Post-Main, .Post-content');
      content=query(container,'.Post-RichText, .RichText, [itemprop="articleBody"]');
      title=query(document,'h1.Post-Title, h1');
    }
    if (!content || own(content) || !textLength(content)) return null;
    var author=query(container,'.AuthorInfo-name, [itemprop="author"] [itemprop="name"], [itemprop="author"]');
    return {html:content.innerHTML, title:compact(title && title.textContent), author:compact(author && author.textContent)};
  }
  function stateEntry(target) {
    var nodes=all(document,'script#js-initialData, script[type="application/json"], script[type="text/json"]');
    for (var i=0;i<nodes.length && i<20;i++) {
      if (nodes[i].textContent.length > 4*1024*1024) continue;
      var state;
      try { state=JSON.parse(nodes[i].textContent); } catch (_) { continue; }
      state=state.initialState || state;
      var entities=state.entities;
      var record=entities && (target.kind==='answer' ? entities.answers : entities.articles);
      record=record && record[target.id];
      if (!record || typeof record.content !== 'string' || !record.content) continue;
      if (record.id !== undefined && String(record.id)!==target.id) continue;
      var question=record.question || (entities.questions && entities.questions[target.question]) || {};
      var author=record.author || {};
      return {html:record.content, title:compact(target.kind==='answer' ? question.title : record.title), author:compact(author.name)};
    }
    return null;
  }
  function safeURL(value, image) {
    value=String(value || '').replace(/^\s+|\s+$/g,'');
    if (!value) return '';
    if (image && /^data:image\/(png|jpeg|jpg|gif|webp|avif);/i.test(value)) return value;
    var a=document.createElement('a'); a.href=value;
    if (/^https?:$/.test(a.protocol) || (!image && a.protocol==='mailto:')) return a.href;
    return '';
  }
  function cleanHTML(html) {
    var wrapper=document.createElement('div'); wrapper.innerHTML=html;
    var tags={DIV:1,SPAN:1,P:1,BR:1,HR:1,H1:1,H2:1,H3:1,H4:1,H5:1,H6:1,STRONG:1,B:1,EM:1,I:1,U:1,S:1,DEL:1,SUB:1,SUP:1,BLOCKQUOTE:1,PRE:1,CODE:1,UL:1,OL:1,LI:1,TABLE:1,THEAD:1,TBODY:1,TFOOT:1,TR:1,TH:1,TD:1,FIGURE:1,FIGCAPTION:1,IMG:1,A:1};
    var remove=all(wrapper,'script, style, link, iframe, object, embed, form, input, button, textarea, select, noscript');
    for(var i=remove.length-1;i>=0;i--) remove[i].parentNode.removeChild(remove[i]);
    var nodes=all(wrapper,'*');
    for(i=nodes.length-1;i>=0;i--) {
      var node=nodes[i];
      if(!node.parentNode) continue;
      if(!tags[node.tagName]) {
        while(node.firstChild) node.parentNode.insertBefore(node.firstChild,node);
        node.parentNode.removeChild(node); continue;
      }
      var href=node.tagName==='A' ? safeURL(node.getAttribute('href'),false) : '';
      var src=node.tagName==='IMG' ? safeURL(node.getAttribute('data-original') || node.getAttribute('data-actualsrc') || node.getAttribute('data-src') || node.getAttribute('src'),true) : '';
      var alt=node.tagName==='IMG' ? node.getAttribute('alt') || '' : '';
      var start=node.tagName==='OL' ? node.getAttribute('start') : null;
      var colspan=/^(TH|TD)$/.test(node.tagName) ? node.getAttribute('colspan') : null;
      var rowspan=/^(TH|TD)$/.test(node.tagName) ? node.getAttribute('rowspan') : null;
      while(node.attributes.length) node.removeAttribute(node.attributes[0].name);
      if(href) { node.setAttribute('href',href); node.setAttribute('rel','noopener noreferrer'); }
      if(node.tagName==='IMG') {
        if(!src) { node.parentNode.removeChild(node); continue; }
        node.setAttribute('src',src); node.setAttribute('alt',alt);
      }
      if(start && /^-?\d{1,5}$/.test(start)) node.setAttribute('start',start);
      if(colspan && /^\d{1,2}$/.test(colspan)) node.setAttribute('colspan',colspan);
      if(rowspan && /^\d{1,2}$/.test(rowspan)) node.setAttribute('rowspan',rowspan);
    }
    return wrapper;
  }
  function hash(value) { var h=2166136261; for(var i=0;i<value.length;i++) { h^=value.charCodeAt(i); h+=(h<<1)+(h<<4)+(h<<7)+(h<<8)+(h<<24); } return String(h>>>0); }
  function makeButton(label, action) {
    var button=document.createElement('button'); button.type='button'; button.textContent=label;
    button.addEventListener('click',function(event){event.preventDefault();event.stopPropagation();action();});
    return button;
  }
  function ensureStyle() {
    if(byID(styleID)) return;
    var style=document.createElement('style'); style.id=styleID;
    style.textContent='html.zh-public-reader-active, html.zh-public-reader-active body{height:auto!important;min-height:100%!important;max-height:none!important;overflow:visible!important;overflow-y:auto!important;position:static!important;background:#fff!important;color:#111!important;touch-action:auto!important}' +
      'body.zh-public-reader-active{margin:0!important;padding:0!important}' +
      'body.zh-public-reader-active>:not(#'+viewID+'):not(#'+controlsID+'):not(#eink-md-buttons):not(#eink-md-controls):not(script):not(style):not(link){display:none!important}' +
      '#'+viewID+'{display:block!important;box-sizing:border-box!important;width:100%!important;max-width:860px!important;margin:0 auto!important;padding:14px 12px 150px!important;font:18px/1.75 sans-serif!important;color:#111!important;background:#fff!important;overflow-wrap:break-word!important;word-wrap:break-word!important}' +
      '#'+viewID+'[hidden]{display:none!important}' +
      '#'+viewID+' *{box-sizing:border-box;color:inherit;background:transparent;max-width:100%;animation:none!important;transition:none!important}' +
      '#'+viewID+' h1{font-size:1.35em!important;line-height:1.45!important;margin:12px 0!important}' +
      '#'+viewID+' h2,#'+viewID+' h3{font-size:1.15em!important;margin:1em 0 .5em!important}' +
      '#'+viewID+' p,#'+viewID+' figure,#'+viewID+' blockquote{margin:.9em 0!important}' +
      '#'+viewID+' img{display:block!important;width:auto!important;height:auto!important;max-width:100%!important;margin:12px auto!important}' +
      '#'+viewID+' a{text-decoration:underline!important}#'+viewID+' pre{overflow-x:auto!important;white-space:pre!important;font-size:.9em!important}#'+viewID+' ul,#'+viewID+' ol{padding-left:1.5em!important}' +
      '#'+viewID+' table{display:block;overflow-x:auto;border-collapse:collapse}#'+viewID+' td,#'+viewID+' th{border:1px solid #aaa;padding:6px}' +
      '#'+viewID+' .zh-public-reader-meta{font-size:14px!important;border-bottom:1px solid #aaa;padding-bottom:12px}' +
      '#'+controlsID+'{display:block!important;position:fixed!important;left:6px!important;bottom:8px!important;z-index:2147483647!important;max-width:70%!important;background:#fff!important;color:#111!important;padding:3px!important;font:15px/1.5 sans-serif!important}' +
      'html.zh-public-reader-with-eink #'+controlsID+'{bottom:64px!important}' +
      '#'+controlsID+' button{font:inherit!important;min-height:40px!important;margin:2px!important;padding:6px 10px!important;border:1px solid #555!important;border-radius:3px!important;background:#fff!important;color:#111!important;touch-action:manipulation!important}#'+controlsID+' p{margin:3px!important;font:13px/1.5 sans-serif!important}';
    (document.head || document.documentElement).appendChild(style);
  }
  function controls() {
    var root=byID(controlsID); if(root) return root;
    root=document.createElement('div');root.id=controlsID;root.className='eink-zhihu-protected';
    root.appendChild(makeButton('原网页',function(){
      enabled=!enabled;
      if(enabled) refresh(true); else {setActive(false);window.scrollTo(0,savedOriginalY);}
    }));
    root.appendChild(makeButton('重读',function(){enabled=true;refresh(true);}));
    var status=document.createElement('p');status.setAttribute('role','status');root.appendChild(status);
    document.body.appendChild(root);return root;
  }
  function setActive(active) {
    document.documentElement.classList.toggle('zh-public-reader-active',active);
    document.body.classList.toggle('zh-public-reader-active',active);
    var view=byID(viewID);if(view) view.hidden=!active;
    var root=byID(controlsID);
    if(root) root.querySelector('button').textContent=active ? '原网页' : '正文';
  }
  function refresh(force) {
    if(busy || !document.body) return;
    busy=true;if(observer) observer.disconnect();
    try {
      var target=route();var changed=lastRoute!==location.pathname;
      if(changed) {lastRoute=location.pathname;signature='';current=null;enabled=true;setActive(false);var old=byID(viewID);if(old)old.parentNode.removeChild(old);}
      if(!target) {setActive(false);var unused=byID(controlsID);if(unused)unused.parentNode.removeChild(unused);return;}
      ensureStyle();var panel=controls();
      document.documentElement.classList.toggle('zh-public-reader-with-eink',!!byID('eink-md-controls'));
      if(!enabled) return;
      var dom=domEntry(target);var state=stateEntry(target);
      var content=dom ? cleanHTML(dom.html) : null;
      var source=dom;
      if(state) {
        var alternative=cleanHTML(state.html);
        if(!content || textLength(alternative)>textLength(content)) {content=alternative;source=state;}
        else {source.title=source.title || state.title;source.author=source.author || state.author;}
      }
      if(!content || !textLength(content)) {
        if(!current) {setActive(false);panel.querySelector('p').textContent='未找到已加载正文；请在原页确认。';}
        return;
      }
      var next=hash(source.html+'\n'+source.title+'\n'+source.author);
      var active=document.documentElement.classList.contains('zh-public-reader-active');
      var y=window.pageYOffset || document.documentElement.scrollTop || 0;
      if(!active) savedOriginalY=y;
      if(signature!==next || !byID(viewID)) {
        var view=document.createElement('main');view.id=viewID;view.className='eink-zhihu-protected';view.setAttribute('data-answer-id',target.id);
        var title=document.createElement('h1');title.textContent=source.title || (target.kind==='answer' ? '知乎回答' : '知乎专栏文章');view.appendChild(title);
        var meta=document.createElement('p');meta.className='zh-public-reader-meta';meta.appendChild(document.createTextNode((source.author ? source.author+' · ' : '')+'已加载正文 · '));
        var origin=document.createElement('a');origin.href=location.protocol+'//'+location.host+location.pathname;origin.textContent='原文链接';meta.appendChild(origin);view.appendChild(meta);
        content.className='zh-public-reader-content';view.appendChild(content);
        var previous=byID(viewID);if(previous) previous.parentNode.replaceChild(view,previous);else document.body.appendChild(view);
        signature=next;current=source;
      }
      setActive(true);panel.querySelector('p').textContent='已加载 '+textLength(content)+' 字；可切回原页。';
      if(!active || (force && changed)) window.scrollTo(0,0);else window.scrollTo(0,y);
    } finally {
      busy=false;
      if(observer && document.body) observer.observe(document.body,{childList:true,subtree:true});
    }
  }
  function schedule(records) {
    var relevant=false;
    for(var i=0;i<records.length;i++) if(!own(records[i].target)) {relevant=true;break;}
    if(!relevant || pending!==null) return;
    pending=window.setTimeout(function(){pending=null;refresh(false);},350);
  }
  function ready() {
    if(!document.body) {window.setTimeout(ready,100);return;}
    if(typeof MutationObserver!=='undefined') observer=new MutationObserver(schedule);
    refresh(false);
    window.addEventListener('popstate',function(){refresh(false);});
    function watchRoute() {window.clearInterval(routeTimer);routeTimer=window.setInterval(function(){if(lastRoute!==location.pathname)refresh(false);},1000);}
    watchRoute();
    window.addEventListener('pageshow',function(event){if(event.persisted){watchRoute();refresh(false);}});
    window.addEventListener('pagehide',function(){window.clearInterval(routeTimer);if(observer)observer.disconnect();});
  }
  ready();
})();
