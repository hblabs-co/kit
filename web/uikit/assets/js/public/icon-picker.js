// Icon picker — choose a Lucide icon name in a backoffice form.
//
// Enhances an input holding an icon name into a button that shows the
// current icon and name and opens a searchable popover grid. The input
// stays in the form and receives the chosen name (input + change
// events fire), so the server just reads e.g. form value "icon".
//
//   <input type="hidden" name="icon" value="party-popper"
//          data-hb-icon-picker
//          data-index="{{ asset "uikit/icons/lucide-index.json" }}"
//          data-sprite="{{ asset "uikit/icons/lucide-sprite.svg" }}">
//   <script src="{{ asset "uikit/js/public/icon-picker.js" }}" defer></script>
//
// A text input works too (it is visually hidden and keeps `required`
// validation, which then focuses the picker button). Optional
// attributes, all on the input:
//   data-index / data-sprite   asset URLs; default: icons/… next to this
//                              script's js/public/ folder (no cache-buster,
//                              so pass them via {{ asset }} when you can)
//   data-label="Icon"          accessible name of the button / dialog
//   data-placeholder="Choose an icon"
//   data-search-label="Search icons"   data-clear-label="Clear icon"
//   data-empty-label="No icons match"  data-more-label="Show more"
//   data-count-label="{n} icons"       data-loading-label="Loading icons…"
//   data-page-size="120"       icons rendered per page of results
//   data-clearable="false"     no clear button (implied by `required`)
//
// The ~2,000-icon index (≈60 KB gzipped) is fetched on first open and
// shared by every picker on the page; icons render from the sprite
// (≈95 KB gzipped, cached) with <svg><use href="sprite#name">, so the
// trigger shows the current icon before the index is ever loaded.
// Search matches every word of the query against the icon name and
// its Lucide tags (names first). Keyboard: arrows move through the
// grid, Enter picks, Escape closes; focus stays in the search field
// (combobox + listbox with aria-activedescendant).
(function () {
  "use strict";

  var SVG_NS = "http://www.w3.org/2000/svg";
  var NAME_RE = /^[a-z0-9-]+$/;
  var hasPopover = typeof HTMLElement !== "undefined" && HTMLElement.prototype.hasOwnProperty("popover");
  var script = document.currentScript;
  var assetBase = script && script.src ? script.src.replace(/js\/public\/icon-picker\.js(\?.*)?$/, "") : "/static/uikit/";
  var indexCache = {}; // url -> Promise<{icons:[{name,hay}], aliases}>
  var uid = 0;

  function loadIndex(url) {
    if (!indexCache[url]) {
      indexCache[url] = fetch(url, { credentials: "same-origin" }).then(function (r) {
        if (!r.ok) throw new Error("icon index: HTTP " + r.status);
        return r.json();
      }).then(function (raw) {
        return {
          aliases: raw.aliases || {},
          icons: raw.icons.map(function (e) {
            return { name: e[0], hay: e[0].replace(/-/g, " ") + " " + e[1].toLowerCase().replace(/,/g, " ") };
          })
        };
      });
      indexCache[url].catch(function () { delete indexCache[url]; });
    }
    return indexCache[url];
  }

  function svgIcon(sprite, name, cls) {
    var svg = document.createElementNS(SVG_NS, "svg");
    svg.setAttribute("viewBox", "0 0 24 24");
    svg.setAttribute("fill", "none");
    svg.setAttribute("stroke", "currentColor");
    svg.setAttribute("stroke-width", "2");
    svg.setAttribute("stroke-linecap", "round");
    svg.setAttribute("stroke-linejoin", "round");
    svg.setAttribute("aria-hidden", "true");
    svg.setAttribute("focusable", "false");
    if (cls) svg.setAttribute("class", cls);
    if (name) {
      var use = document.createElementNS(SVG_NS, "use");
      use.setAttribute("href", sprite + "#" + name);
      svg.appendChild(use);
    }
    return svg;
  }

  // Each query word must occur in the name or tags. Rank: exact name,
  // name prefix, word in name, tags only; ties keep alphabetical order.
  function search(icons, query) {
    var words = query.toLowerCase().replace(/-/g, " ").split(/\s+/).filter(Boolean);
    if (!words.length) return icons.slice();
    var joined = words.join(" ");
    var hits = [];
    for (var i = 0; i < icons.length; i++) {
      var ic = icons[i];
      var ok = true;
      for (var w = 0; w < words.length && ok; w++) ok = ic.hay.indexOf(words[w]) >= 0;
      if (!ok) continue;
      var name = ic.name.replace(/-/g, " ");
      var rank = name === joined ? 0 : name.indexOf(joined) === 0 ? 1 : name.indexOf(words[0]) >= 0 ? 2 : 3;
      hits.push({ ic: ic, rank: rank, i: i });
    }
    hits.sort(function (a, b) { return a.rank - b.rank || a.i - b.i; });
    return hits.map(function (h) { return h.ic; });
  }

  function attr(input, name, fallback) {
    var v = input.getAttribute(name);
    return v === null || v === "" ? fallback : v;
  }

  function Picker(input) {
    var id = "hb-icon-picker-" + ++uid;
    var indexURL = attr(input, "data-index", assetBase + "icons/lucide-index.json");
    var sprite = attr(input, "data-sprite", assetBase + "icons/lucide-sprite.svg");
    var label = attr(input, "data-label", "Icon");
    var placeholder = attr(input, "data-placeholder", "Choose an icon");
    var pageSize = parseInt(attr(input, "data-page-size", "120"), 10) || 120;
    var clearable = input.getAttribute("data-clearable") !== "false" && !input.required;
    var texts = {
      search: attr(input, "data-search-label", "Search icons"),
      clear: attr(input, "data-clear-label", "Clear icon"),
      empty: attr(input, "data-empty-label", "No icons match"),
      more: attr(input, "data-more-label", "Show more"),
      count: attr(input, "data-count-label", "{n} icons"),
      loading: attr(input, "data-loading-label", "Loading icons…"),
      error: attr(input, "data-error-label", "Could not load icons")
    };
    var index = null;
    var results = [];
    var shown = 0;
    var activeIdx = -1;
    var isOpen = false;
    var debounce = null;

    // ---- DOM ----------------------------------------------------------
    var wrap = document.createElement("div");
    wrap.className = "hb-icon-picker";
    input.parentNode.insertBefore(wrap, input);
    wrap.appendChild(input);
    if (input.type !== "hidden") {
      input.classList.add("hb-icon-picker__native");
      input.setAttribute("tabindex", "-1");
      input.setAttribute("aria-hidden", "true");
    }

    var trigger = document.createElement("button");
    trigger.type = "button";
    trigger.className = "hb-icon-picker__trigger";
    trigger.setAttribute("aria-haspopup", "dialog");
    trigger.setAttribute("aria-expanded", "false");
    trigger.setAttribute("aria-controls", id + "-dialog");
    var triggerIcon = document.createElement("span");
    triggerIcon.className = "hb-icon-picker__preview";
    var triggerName = document.createElement("span");
    triggerName.className = "hb-icon-picker__name";
    trigger.appendChild(triggerIcon);
    trigger.appendChild(triggerName);
    wrap.appendChild(trigger);
    // Reuse an existing <label for=input> as the button's label.
    if (input.id) {
      var lab = document.querySelector('label[for="' + input.id + '"]');
      if (lab) {
        if (!lab.id) lab.id = id + "-label";
        trigger.setAttribute("aria-labelledby", lab.id + " " + id + "-name");
        triggerName.id = id + "-name";
        lab.addEventListener("click", function (e) {
          e.preventDefault();
          trigger.focus();
        });
      }
    }

    var clearBtn = null;
    if (clearable) {
      clearBtn = document.createElement("button");
      clearBtn.type = "button";
      clearBtn.className = "hb-icon-picker__clear";
      clearBtn.setAttribute("aria-label", texts.clear);
      clearBtn.appendChild(svgIcon("", "", ""));
      clearBtn.firstChild.innerHTML = '<path d="M18 6 6 18M6 6l12 12"/>';
      clearBtn.addEventListener("click", function () {
        setValue("");
        trigger.focus();
      });
      wrap.appendChild(clearBtn);
    }

    var dialog = document.createElement("div");
    dialog.className = "hb-icon-picker__popover";
    dialog.id = id + "-dialog";
    dialog.setAttribute("role", "dialog");
    dialog.setAttribute("aria-label", label);
    if (hasPopover) dialog.setAttribute("popover", "auto");
    else dialog.hidden = true;

    var searchEl = document.createElement("input");
    searchEl.type = "search";
    searchEl.className = "hb-icon-picker__search";
    searchEl.placeholder = texts.search;
    searchEl.autocomplete = "off";
    searchEl.spellcheck = false;
    searchEl.setAttribute("aria-label", texts.search);
    searchEl.setAttribute("role", "combobox");
    searchEl.setAttribute("aria-autocomplete", "list");
    searchEl.setAttribute("aria-expanded", "true");
    searchEl.setAttribute("aria-controls", id + "-list");

    var status = document.createElement("p");
    status.className = "hb-icon-picker__status";
    status.setAttribute("aria-live", "polite");

    var grid = document.createElement("div");
    grid.className = "hb-icon-picker__grid";
    grid.id = id + "-list";
    grid.setAttribute("role", "listbox");
    grid.setAttribute("aria-label", label);

    var more = document.createElement("button");
    more.type = "button";
    more.className = "hb-icon-picker__more";
    more.tabIndex = -1; // the grid is reached with arrows from the search field
    more.hidden = true;

    dialog.appendChild(searchEl);
    dialog.appendChild(status);
    dialog.appendChild(grid);
    dialog.appendChild(more);
    wrap.appendChild(dialog);

    // ---- Value --------------------------------------------------------
    function canonical(name) {
      return index && index.aliases[name] ? index.aliases[name] : name;
    }

    function renderTrigger() {
      var v = input.value.trim();
      triggerIcon.innerHTML = "";
      if (v && NAME_RE.test(v)) triggerIcon.appendChild(svgIcon(sprite, v, "hb-icon-picker__svg"));
      triggerName.textContent = v || placeholder;
      wrap.toggleAttribute("data-empty", !v);
      if (!trigger.hasAttribute("aria-labelledby")) trigger.setAttribute("aria-label", label + ": " + (v || placeholder));
      if (clearBtn) clearBtn.hidden = !v;
    }

    function setValue(name) {
      if (input.value === name) {
        renderTrigger();
        return;
      }
      input.value = name;
      wrap.removeAttribute("data-invalid");
      trigger.removeAttribute("aria-invalid");
      renderTrigger();
      input.dispatchEvent(new Event("input", { bubbles: true }));
      input.dispatchEvent(new Event("change", { bubbles: true }));
    }

    // `required` on a text input: the native bubble would point at
    // the hidden field, so flag and focus the picker button instead.
    input.addEventListener("invalid", function (e) {
      e.preventDefault();
      wrap.setAttribute("data-invalid", "");
      trigger.setAttribute("aria-invalid", "true");
      trigger.focus();
    });

    // ---- Results ------------------------------------------------------
    function option(ic, i) {
      var el = document.createElement("div");
      el.className = "hb-icon-picker__option";
      el.id = id + "-opt-" + i;
      el.setAttribute("role", "option");
      el.setAttribute("aria-label", ic.name);
      el.title = ic.name;
      el.setAttribute("data-index", String(i));
      if (ic.name === canonical(input.value)) el.setAttribute("aria-selected", "true");
      else el.setAttribute("aria-selected", "false");
      el.appendChild(svgIcon(sprite, ic.name, ""));
      return el;
    }

    function renderPage() {
      var end = Math.min(results.length, shown + pageSize);
      var frag = document.createDocumentFragment();
      for (var i = shown; i < end; i++) frag.appendChild(option(results[i], i));
      grid.appendChild(frag);
      shown = end;
      var left = results.length - shown;
      more.hidden = left <= 0;
      more.textContent = texts.more + " (" + left + ")";
    }

    function runSearch() {
      var q = searchEl.value;
      results = search(index.icons, q);
      if (!q.trim() && input.value) {
        // Current icon first, so it is visible and active on open.
        var cur = canonical(input.value);
        for (var i = 0; i < results.length; i++) {
          if (results[i].name === cur) {
            results.unshift(results.splice(i, 1)[0]);
            break;
          }
        }
      }
      grid.innerHTML = "";
      shown = 0;
      renderPage();
      status.textContent = results.length ? texts.count.replace("{n}", String(results.length)) : texts.empty;
      setActive(results.length ? 0 : -1, false);
      grid.scrollTop = 0;
    }

    function options() {
      return grid.children;
    }

    function setActive(i, scroll) {
      var opts = options();
      if (activeIdx >= 0 && opts[activeIdx]) opts[activeIdx].classList.remove("is-active");
      activeIdx = i;
      if (i < 0 || !opts[i]) {
        searchEl.removeAttribute("aria-activedescendant");
        return;
      }
      opts[i].classList.add("is-active");
      searchEl.setAttribute("aria-activedescendant", opts[i].id);
      if (scroll !== false && opts[i].scrollIntoView) opts[i].scrollIntoView({ block: "nearest" });
    }

    function columns() {
      var opts = options();
      if (!opts.length) return 1;
      var top = opts[0].offsetTop;
      var n = 1;
      while (n < opts.length && opts[n].offsetTop === top) n++;
      return n;
    }

    function move(delta) {
      if (!results.length) return;
      var target = activeIdx < 0 ? 0 : activeIdx + delta;
      if (target >= shown && shown < results.length) renderPage();
      target = Math.max(0, Math.min(shown - 1, target));
      setActive(target);
    }

    function choose(i) {
      if (!results[i]) return;
      setValue(results[i].name);
      close(true);
    }

    // ---- Open / close ------------------------------------------------
    function place() {
      var r = trigger.getBoundingClientRect();
      var vw = document.documentElement.clientWidth;
      var vh = window.innerHeight;
      var w = dialog.offsetWidth;
      var h = dialog.offsetHeight;
      var left = Math.max(8, Math.min(r.left, vw - w - 8));
      var top = r.bottom + 6;
      if (top + h > vh - 8 && r.top - h - 6 >= 8) top = r.top - h - 6;
      dialog.style.left = left + "px";
      dialog.style.top = Math.max(8, top) + "px";
    }

    function open() {
      if (isOpen) return;
      isOpen = true;
      if (hasPopover) {
        try {
          dialog.showPopover();
        } catch (e) {}
      } else {
        dialog.hidden = false;
      }
      trigger.setAttribute("aria-expanded", "true");
      wrap.setAttribute("data-open", "");
      place();
      searchEl.value = "";
      searchEl.focus();
      if (index) {
        runSearch();
        return;
      }
      status.textContent = texts.loading;
      loadIndex(indexURL).then(function (ix) {
        index = ix;
        if (isOpen) {
          runSearch();
          place();
        }
      }, function () {
        status.textContent = texts.error;
      });
    }

    function close(focusTrigger) {
      if (!isOpen) return;
      isOpen = false;
      if (hasPopover) {
        try {
          dialog.hidePopover();
        } catch (e) {}
      } else {
        dialog.hidden = true;
      }
      trigger.setAttribute("aria-expanded", "false");
      wrap.removeAttribute("data-open");
      if (focusTrigger) trigger.focus();
    }

    // ---- Events -------------------------------------------------------
    trigger.addEventListener("click", function () {
      if (isOpen) close(false);
      else open();
    });
    trigger.addEventListener("keydown", function (e) {
      if (e.key === "ArrowDown" || e.key === "ArrowUp") {
        e.preventDefault();
        open();
      }
    });
    // Popover light-dismiss (outside click, Escape handled by the UA)
    // closes without our help; keep state in sync.
    if (hasPopover) {
      dialog.addEventListener("toggle", function (e) {
        if (e.newState === "closed" && isOpen) {
          isOpen = false;
          trigger.setAttribute("aria-expanded", "false");
          wrap.removeAttribute("data-open");
        }
      });
    } else {
      document.addEventListener("pointerdown", function (e) {
        if (isOpen && !wrap.contains(e.target)) close(false);
      });
    }
    // Clicking the trigger while open: the popover light-dismisses on
    // pointerdown, then the click would reopen it. Remember that.
    trigger.addEventListener("pointerdown", function () {
      trigger.wasOpen = isOpen;
    });
    trigger.addEventListener("click", function (e) {
      if (trigger.wasOpen) {
        trigger.wasOpen = false;
        if (!isOpen) e.stopImmediatePropagation();
      }
    }, true);

    dialog.addEventListener("focusout", function (e) {
      if (isOpen && e.relatedTarget && !dialog.contains(e.relatedTarget) && e.relatedTarget !== trigger) close(false);
    });
    dialog.addEventListener("keydown", function (e) {
      if (e.key === "Escape") {
        e.preventDefault();
        close(true);
      }
    });

    searchEl.addEventListener("input", function () {
      clearTimeout(debounce);
      debounce = setTimeout(function () {
        debounce = null;
        if (index) runSearch();
      }, 120);
    });
    searchEl.addEventListener("keydown", function (e) {
      var k = e.key;
      if (k === "ArrowRight" && searchEl.value && searchEl.selectionStart < searchEl.value.length) return;
      if (k === "ArrowLeft" && searchEl.value && searchEl.selectionStart > 0) return;
      if (k === "ArrowDown") move(activeIdx < 0 ? 0 : columns());
      else if (k === "ArrowUp") move(-columns());
      else if (k === "ArrowRight") move(1);
      else if (k === "ArrowLeft") move(-1);
      else if (k === "PageDown") move(columns() * 4);
      else if (k === "PageUp") move(-columns() * 4);
      else if (k === "Enter") {
        if (debounce && index) {
          clearTimeout(debounce);
          debounce = null;
          runSearch();
        }
        if (activeIdx >= 0) choose(activeIdx);
      } else return;
      e.preventDefault();
    });

    grid.addEventListener("click", function (e) {
      var opt = e.target.closest ? e.target.closest(".hb-icon-picker__option") : null;
      if (opt) choose(parseInt(opt.getAttribute("data-index"), 10));
    });
    grid.addEventListener("pointermove", function (e) {
      var opt = e.target.closest ? e.target.closest(".hb-icon-picker__option") : null;
      if (opt) {
        var i = parseInt(opt.getAttribute("data-index"), 10);
        if (i !== activeIdx) setActive(i, false);
      }
    });
    // Keep focus in the search field when clicking inside the grid.
    grid.addEventListener("mousedown", function (e) { e.preventDefault(); });
    more.addEventListener("mousedown", function (e) { e.preventDefault(); });
    more.addEventListener("click", function () {
      renderPage();
      searchEl.focus();
    });
    // Scrolling to the end of the grid loads the next page.
    grid.addEventListener("scroll", function () {
      if (shown < results.length && grid.scrollTop + grid.clientHeight >= grid.scrollHeight - 48) renderPage();
    }, { passive: true });
    window.addEventListener("resize", function () { if (isOpen) place(); });
    window.addEventListener("scroll", function (e) {
      if (isOpen && !dialog.contains(e.target)) place();
    }, { passive: true, capture: true });

    renderTrigger();
    input.hbIconPicker = this;
    this.open = open;
    this.close = function () { close(false); };
    this.setValue = setValue;
  }

  function init(input) {
    if (!input || input.hbIconPicker) return input && input.hbIconPicker;
    return new Picker(input);
  }

  function initAll(scope) {
    var list = (scope || document).querySelectorAll("input[data-hb-icon-picker]");
    for (var i = 0; i < list.length; i++) init(list[i]);
  }

  window.hbIconPicker = { init: init, initAll: initAll };
  initAll(document);
})();
