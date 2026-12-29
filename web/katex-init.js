(function () {
  "use strict";

  var started = false;

  function emit(name) {
    var event;
    if (typeof window.CustomEvent === "function") {
      event = new window.CustomEvent(name);
    } else if (document.createEvent) {
      event = document.createEvent("Event");
      event.initEvent(name, false, false);
    }
    if (event) {
      document.dispatchEvent(event);
    }
  }

  function setState(state, renderedCount, errorCount, durationMs) {
    window.__katexRuntime = {
      state: state,
      version: window.katex && window.katex.version ? window.katex.version : "",
      renderedCount: renderedCount,
      errorCount: errorCount,
      durationMs: durationMs
    };
    emit("katex-render-" + state);
  }

  function renderMath() {
    var root;
    var startedAt;
    var errorCount = 0;
    var renderedCount;

    if (started) {
      return;
    }
    started = true;
    startedAt = new Date().getTime();
    root = document.querySelector("main");

    if (!root || typeof window.katex === "undefined" || typeof window.renderMathInElement !== "function") {
      setState("failed", 0, 1, new Date().getTime() - startedAt);
      return;
    }

    try {
      window.renderMathInElement(root, {
        delimiters: [
          { left: "$$", right: "$$", display: true },
          { left: "\\[", right: "\\]", display: true },
          { left: "\\(", right: "\\)", display: false }
        ],
        ignoredTags: ["script", "noscript", "style", "textarea", "pre", "code", "option"],
        ignoredClasses: ["no-katex"],
        throwOnError: false,
        strict: "warn",
        trust: false,
        output: "html",
        errorCallback: function (message, error) {
          errorCount += 1;
          if (window.console && typeof window.console.warn === "function") {
            window.console.warn(message, error);
          }
        }
      });
      renderedCount = root.querySelectorAll(".katex").length;
      setState("ready", renderedCount, errorCount, new Date().getTime() - startedAt);
    } catch (error) {
      if (root.className.indexOf("katex-render-error") === -1) {
        root.className += " katex-render-error";
      }
      setState("failed", 0, errorCount + 1, new Date().getTime() - startedAt);
      if (window.console && typeof window.console.warn === "function") {
        window.console.warn("KaTeX rendering failed; showing formula source instead.", error);
      }
    }
  }

  if (window.__readerDiagnosticDeferRendering === true) {
    window.__katexDiagnosticStart = renderMath;
    return;
  }

  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", renderMath, { once: true });
  } else {
    renderMath();
  }
})();
