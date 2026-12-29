(function () {
  "use strict";

  function showSource(pre, error) {
    pre.classList.add("mermaid-error");
    pre.title = "Mermaid could not render this diagram; showing the source instead.";
    console.warn("Mermaid rendering failed; showing source:", error);
  }

  function showAllSources(error) {
    var blocks = document.querySelectorAll("pre > code.language-mermaid");
    for (var i = 0; i < blocks.length; i += 1) {
      showSource(blocks[i].parentElement, error);
    }
  }

  var renderingStarted = false;

  function usesLegacyCompatibilityMode() {
    return (
      window.__mermaidRuntime &&
      window.__mermaidRuntime.compatibilityMode === true
    );
  }

  function legacyVerticalLayout(source) {
    if (!usesLegacyCompatibilityMode()) {
      return source;
    }

    // Place this on its own Mermaid comment line when a particular diagram
    // should stay horizontal on an older reader.
    if (/^\s*%%\s*reader-keep-horizontal\s*%%\s*$/im.test(source)) {
      return source;
    }

    // Flowcharts have an explicit top-level direction. Deliberately do not
    // rewrite nested subgraph directions: a horizontal row inside a vertical
    // chart is often intentional and is usually still readable on e-ink.
    if (/^\s*(?:flowchart|graph)\s+(?:LR|RL)\b/im.test(source)) {
      return source.replace(
        /^(\s*(?:flowchart|graph)\s+)(?:LR|RL)\b/im,
        "$1TB"
      );
    }

    // Class and state diagrams use a separate direction statement. Only
    // change the first explicit horizontal direction on these diagram types.
    if (/^\s*(?:classDiagram(?:-v2)?|stateDiagram(?:-v2)?)\b/im.test(source)) {
      return source.replace(/^(\s*direction\s+)(?:LR|RL)\b/im, "$1TB");
    }

    return source;
  }

  async function renderMermaidBlocks() {
    if (renderingStarted) {
      return;
    }
    renderingStarted = true;

    var blocks = Array.from(
      document.querySelectorAll("pre > code.language-mermaid")
    );

    if (blocks.length === 0) {
      return;
    }

    if (typeof window.mermaid === "undefined") {
      showAllSources(new Error("Mermaid failed to load"));
      return;
    }

    window.mermaid.initialize({
      startOnLoad: false,
      securityLevel: "strict",
      suppressErrorRendering: true,
      theme: window.matchMedia("(prefers-color-scheme: dark)").matches
        ? "dark"
        : "default"
    });

    for (var i = 0; i < blocks.length; i += 1) {
      var code = blocks[i];
      var pre = code.parentElement;
      var source = code.textContent;
      var renderSource = legacyVerticalLayout(source);

      try {
        var isValid = await window.mermaid.parse(renderSource, {
          suppressErrors: true
        });
        if (!isValid) {
          throw new Error("Invalid Mermaid syntax");
        }

        var result = await window.mermaid.render(
          "mermaid-diagram-" + Date.now() + "-" + i,
          renderSource
        );
        var container = document.createElement("div");
        container.className = "mermaid";
        container.innerHTML = result.svg;
        pre.replaceWith(container);
        if (result.bindFunctions) {
          result.bindFunctions(container);
        }
      } catch (error) {
        showSource(pre, error);
      }
    }
  }

  function startWhenLibraryIsReady() {
    if (window.__mermaidLibraryState === "ready") {
      renderMermaidBlocks();
      return;
    }
    if (window.__mermaidLibraryState === "failed") {
      showAllSources(new Error("Mermaid failed to load"));
      return;
    }

    document.addEventListener("mermaid-library-ready", renderMermaidBlocks, {
      once: true
    });
    document.addEventListener(
      "mermaid-library-failed",
      function () {
        showAllSources(new Error("Mermaid failed to load"));
      },
      { once: true }
    );
  }

  if (window.__readerDiagnosticDeferRendering === true) {
    window.__mermaidDiagnosticStart = startWhenLibraryIsReady;
    return;
  }

  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", startWhenLibraryIsReady, {
      once: true
    });
  } else {
    startWhenLibraryIsReady();
  }
})();
