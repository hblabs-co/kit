// Copy to the clipboard, and copy buttons for .hb-code blocks.
//
// window.hbCopy(text) resolves true once text is on the clipboard:
// Clipboard API, else a hidden textarea + execCommand("copy"). It is
// the one copy routine of the kit; share.js uses it, so load this file
// before share.js.
//
// Every .hb-code block gets a small ghost button that copies the text
// of its <code> (or <pre>) element. Labels come from the block's
// data-copy-label / data-copied-label attributes so pages can
// translate them; English defaults otherwise.
//
//   <div class="hb-code" data-copy-label="Copy" data-copied-label="Copied">
//     <pre><code>go install example.com/tool@latest</code></pre>
//   </div>
//   <script src="{{ asset "uikit/js/public/copy.js" }}" defer></script>
(function () {
  "use strict";

  function fallbackCopy(text) {
    var ta = document.createElement("textarea");
    ta.value = text;
    ta.setAttribute("readonly", "");
    ta.style.position = "fixed";
    ta.style.top = "-1000px";
    ta.style.opacity = "0";
    document.body.appendChild(ta);
    var sel = document.getSelection(), prev = sel && sel.rangeCount ? sel.getRangeAt(0) : null;
    ta.select();
    ta.setSelectionRange(0, text.length);
    var ok = false;
    try {
      ok = document.execCommand("copy");
    } catch (e) {
      ok = false;
    }
    document.body.removeChild(ta);
    if (prev && sel) {
      sel.removeAllRanges();
      sel.addRange(prev);
    }
    return ok;
  }

  // copy resolves true when text is on the clipboard.
  function copy(text) {
    if (navigator.clipboard && window.isSecureContext !== false) {
      return navigator.clipboard.writeText(text).then(
        function () { return true; },
        function () { return fallbackCopy(text); }
      );
    }
    return Promise.resolve(fallbackCopy(text));
  }

  window.hbCopy = copy;

  document.querySelectorAll(".hb-code").forEach(function (block) {
    var source = block.querySelector("code") || block.querySelector("pre");
    if (!source) return;
    var label = block.getAttribute("data-copy-label") || "Copy";
    var done = block.getAttribute("data-copied-label") || "Copied";
    var btn = document.createElement("button");
    btn.type = "button";
    btn.className = "hb-btn hb-btn--ghost hb-btn--sm hb-code__copy";
    btn.textContent = label;
    btn.addEventListener("click", function () {
      copy(source.textContent).then(function (ok) {
        if (!ok) return;
        btn.textContent = done;
        setTimeout(function () { btn.textContent = label; }, 1600);
      });
    });
    block.appendChild(btn);
  });
})();
