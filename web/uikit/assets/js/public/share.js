// Share — WhatsApp / Telegram / email links, copy-link, native share.
//
// Progressive enhancement: the server renders the links (uikit.Share
// in Go, or the markup below by hand), which work without JS. This
// script reveals and wires the copy button and, where the Web Share
// API exists, the native share button.
//
//   <div class="hb-share" data-hb-share data-url="https://example.com/x"
//        data-title="Page title" role="group" aria-label="Share">
//     <a class="hb-share__btn hb-share__btn--whatsapp" target="_blank" rel="noopener"
//        href="https://wa.me/?text=Page%20title%0Ahttps%3A%2F%2Fexample.com%2Fx">
//       <span class="hb-share__icon" aria-hidden="true"><svg>…</svg></span>
//       <span class="hb-share__label">WhatsApp</span></a>
//     <button class="hb-share__btn hb-share__btn--copy" type="button" data-hb-share-copy
//             data-copy-label="Copy link" data-copied-label="Link copied">
//       <span class="hb-share__icon" aria-hidden="true">
//         <svg class="hb-share__glyph">…link…</svg>
//         <svg class="hb-share__check" viewBox="0 0 24 24"><path pathLength="1" d="M20 6 9 17l-5-5"/></svg>
//       </span>
//       <span class="hb-share__label" data-hb-share-label>Copy link</span></button>
//     <button class="hb-share__btn hb-share__btn--native" type="button" data-hb-share-native hidden>
//       …<span class="hb-share__label">More…</span></button>
//     <span class="hb-share__status" data-hb-share-status role="status" aria-live="polite"></span>
//   </div>
//   <script src="{{ asset "uikit/js/public/share.js" }}" defer></script>
//
// Root attributes: data-url (default: the page URL without #hash),
// data-title (default: document.title), data-text (optional message
// for the native share sheet), data-copied-ms (default 2000).
//
// Copy: Clipboard API, else a hidden textarea + execCommand("copy"),
// else a prompt() with the URL selected. On success the button gets
// .is-copied (the link icon gives way to a check drawn with a stroke
// animation, see share.css), its label reads data-copied-label, the
// status region announces it, and everything reverts after
// data-copied-ms. Events: "hb-share:copied" and "hb-share:shared"
// bubble from the root.
//
// Content inserted later: window.hbShare.initAll(container).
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

  function emit(root, name, detail) {
    var ev;
    try {
      ev = new CustomEvent(name, { bubbles: true, detail: detail });
    } catch (e) {
      ev = document.createEvent("CustomEvent");
      ev.initCustomEvent(name, true, false, detail);
    }
    root.dispatchEvent(ev);
  }

  function init(root) {
    if (root.hasAttribute("data-hb-share-ready")) return;
    var url = root.getAttribute("data-url") || location.href.split("#")[0];
    var title = root.getAttribute("data-title") || document.title;
    var text = root.getAttribute("data-text") || "";
    var holdMs = parseInt(root.getAttribute("data-copied-ms"), 10) || 2000;
    var status = root.querySelector("[data-hb-share-status]");
    if (!status) {
      status = document.createElement("span");
      status.className = "hb-share__status";
      status.setAttribute("role", "status");
      status.setAttribute("aria-live", "polite");
      root.appendChild(status);
    }

    Array.prototype.forEach.call(root.querySelectorAll("[data-hb-share-copy]"), function (btn) {
      var label = btn.querySelector("[data-hb-share-label]");
      var copyLabel = btn.getAttribute("data-copy-label") || (label ? label.textContent : "Copy link");
      var copiedLabel = btn.getAttribute("data-copied-label") || "Link copied";
      var timer = null;
      function reset() {
        timer = null;
        btn.classList.remove("is-copied");
        btn.removeAttribute("data-copied");
        if (label) label.textContent = copyLabel;
        if (btn.hasAttribute("title")) btn.setAttribute("title", copyLabel);
        status.textContent = "";
      }
      btn.addEventListener("click", function () {
        copy(url).then(function (ok) {
          if (!ok) {
            window.prompt(copyLabel, url);
            return;
          }
          if (timer) clearTimeout(timer);
          // Restart the check animation on a repeated click.
          btn.classList.remove("is-copied");
          void btn.offsetWidth;
          btn.classList.add("is-copied");
          btn.setAttribute("data-copied", "");
          if (label) label.textContent = copiedLabel;
          if (btn.hasAttribute("title")) btn.setAttribute("title", copiedLabel);
          status.textContent = copiedLabel;
          emit(root, "hb-share:copied", { url: url });
          timer = setTimeout(reset, holdMs);
        });
      });
    });

    if (typeof navigator.share === "function") {
      Array.prototype.forEach.call(root.querySelectorAll("[data-hb-share-native]"), function (btn) {
        btn.hidden = false;
        btn.addEventListener("click", function () {
          var data = { title: title, url: url };
          if (text) data.text = text;
          navigator.share(data).then(function () {
            emit(root, "hb-share:shared", { url: url });
          }, function () {});
        });
      });
    }

    root.setAttribute("data-hb-share-ready", "");
  }

  function initAll(scope) {
    Array.prototype.forEach.call((scope || document).querySelectorAll("[data-hb-share]"), init);
  }

  window.hbShare = { initAll: initAll, copy: copy };
  initAll(document);
})();
