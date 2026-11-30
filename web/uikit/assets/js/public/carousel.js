// Carousel — scroll-snap rail with dots, autoplay, drag, keyboard.
//
// Progressive enhancement: the markup alone is a horizontally
// scrollable, snapping list (carousel.css). This script adds the dots,
// prev/next, mouse drag, arrow keys and an infinite autoplay that
// rewinds to the first slide (smooth scroll) after the last one.
//
//   <section class="hb-carousel" data-hb-carousel data-autoplay="5000"
//            aria-label="Reviews">
//     <ul class="hb-carousel__track">
//       <li class="hb-carousel__slide">…</li>
//       <li class="hb-carousel__slide">…</li>
//     </ul>
//     <!-- optional -->
//     <button type="button" class="hb-carousel__nav hb-carousel__nav--prev"
//             data-hb-carousel-prev aria-label="Previous">‹</button>
//     <button type="button" class="hb-carousel__nav hb-carousel__nav--next"
//             data-hb-carousel-next aria-label="Next">›</button>
//     <ol class="hb-carousel__dots"></ol>  <!-- created when missing -->
//   </section>
//   <script src="{{ asset "uikit/js/public/carousel.js" }}" defer></script>
//
// Root attributes (all optional):
//   data-autoplay="5000"    ms per slide; absent or 0 = no autoplay
//   data-resume="8000"      ms of calm after a user interaction before
//                           autoplay resumes (default 2 × autoplay)
//   data-dots="false"       no dots row
//   data-slide-label="{n} of {total}"      per-slide aria-label
//   data-dot-label="Go to slide {n}"       per-dot aria-label
//   data-roledescription="carousel"        aria-roledescription
//   data-slide-roledescription="slide"
//   data-pause-label / data-play-label     labels for an optional
//                           [data-hb-carousel-toggle] play/pause button
//
// Why rewind and not a clone-based loop: cloning slides to fake an
// endless strip duplicates focusable links and ids, makes screen
// readers count phantom slides, and has to teleport scrollLeft while
// native touch momentum and scroll-snap are moving it, which janks on
// iOS. A smooth scroll back to the start keeps the DOM honest and the
// rail fully native; the dots stretch back to the first pill.
//
// Autoplay pauses on hover, on keyboard focus inside, while dragging
// or touching, when the tab is hidden or the carousel is off screen,
// and never runs under prefers-reduced-motion. After any user
// interaction it waits data-resume ms before advancing again.
//
// Content inserted later (htmx, fetch): call
// window.hbCarousel.initAll(container) — init is idempotent.
(function () {
  "use strict";

  var DRAG_THRESHOLD = 6; // px of mouse travel before a press becomes a drag
  var motionQuery = window.matchMedia ? window.matchMedia("(prefers-reduced-motion: reduce)") : null;

  function reducedMotion() {
    return !!(motionQuery && motionQuery.matches);
  }

  function fmt(tpl, n, total) {
    return tpl.replace(/\{n\}/g, String(n)).replace(/\{total\}/g, String(total));
  }

  function onMotionChange(fn) {
    if (!motionQuery) return;
    if (motionQuery.addEventListener) motionQuery.addEventListener("change", fn);
    else if (motionQuery.addListener) motionQuery.addListener(fn);
  }

  function isTypingTarget(el) {
    return !!(el && el.closest && el.closest("input, textarea, select, [contenteditable=''], [contenteditable='true']"));
  }

  function focusVisible(el) {
    try {
      return el.matches(":focus-visible");
    } catch (e) {
      return true;
    }
  }

  function Carousel(root) {
    var track = root.querySelector("[data-hb-carousel-track]") || root.querySelector(".hb-carousel__track");
    if (!track) return;
    var self = this;
    var interval = parseInt(root.getAttribute("data-autoplay"), 10) || 0;
    var resumeDelay = parseInt(root.getAttribute("data-resume"), 10);
    if (isNaN(resumeDelay)) resumeDelay = interval * 2;
    var slides = [];
    var stops = []; // [{left, slide}] distinct reachable snap positions
    var active = 0;
    var dotsEl = null;
    var dots = [];
    var dotsKey = "";
    var timer = null;
    var resumeAt = 0;
    var paused = {}; // reason -> true
    var lockUntil = 0; // ignore scroll-sync while a programmatic scroll runs
    var lockTarget = -1;
    var drag = null;
    var suppressClick = false;
    var ticking = false;

    // ---- ARIA ---------------------------------------------------------
    if (!root.hasAttribute("role")) root.setAttribute("role", "region");
    root.setAttribute("aria-roledescription", root.getAttribute("data-roledescription") || "carousel");
    if (/^(UL|OL)$/.test(track.tagName)) track.setAttribute("role", "group");
    if (!track.hasAttribute("tabindex")) track.setAttribute("tabindex", "0");

    function labelSlides() {
      slides = Array.prototype.slice.call(track.children);
      var tpl = root.getAttribute("data-slide-label") || "{n} of {total}";
      var role = root.getAttribute("data-slide-roledescription") || "slide";
      slides.forEach(function (s, i) {
        s.setAttribute("role", "group");
        s.setAttribute("aria-roledescription", role);
        // Author-provided labels win; ours are marked so they can be
        // renumbered when slides are added or removed.
        if (!s.hasAttribute("aria-label") || s.hasAttribute("data-hb-auto-label")) {
          s.setAttribute("aria-label", fmt(tpl, i + 1, slides.length));
          s.setAttribute("data-hb-auto-label", "");
        }
      });
    }

    // ---- Geometry -----------------------------------------------------
    // A stop is where scroll-snap would rest for a slide, clamped to the
    // scroll range. Slides that clamp to the same position (the last
    // few when several are visible at once) share one stop, so there is
    // exactly one dot per reachable position.
    function measure() {
      var cs = getComputedStyle(track);
      var padStart = parseFloat(cs.scrollPaddingLeft) || 0;
      var padEnd = parseFloat(cs.scrollPaddingRight) || 0;
      var max = Math.max(0, track.scrollWidth - track.clientWidth);
      var tr = track.getBoundingClientRect();
      var base = tr.left + track.clientLeft - track.scrollLeft;
      var next = [];
      slides.forEach(function (s, i) {
        var r = s.getBoundingClientRect();
        var x = r.left - base;
        var align = getComputedStyle(s).scrollSnapAlign || "start";
        align = align.split(" ").pop();
        var left;
        if (align === "center") left = x + r.width / 2 - track.clientWidth / 2;
        else if (align === "end") left = x + r.width - track.clientWidth + padEnd;
        else left = x - padStart;
        left = Math.round(Math.min(max, Math.max(0, left)));
        if (next.length && Math.abs(left - next[next.length - 1].left) < 2) return;
        next.push({ left: left, slide: i });
      });
      if (!next.length) next.push({ left: 0, slide: 0 });
      stops = next;
      if (active >= stops.length) active = stops.length - 1;
    }

    function nearest(x) {
      var best = 0;
      var dist = Infinity;
      for (var i = 0; i < stops.length; i++) {
        var d = Math.abs(stops[i].left - x);
        if (d < dist) {
          dist = d;
          best = i;
        }
      }
      return best;
    }

    // ---- Dots ---------------------------------------------------------
    function buildDots() {
      if (root.getAttribute("data-dots") === "false") return;
      if (!dotsEl) {
        dotsEl = root.querySelector("[data-hb-carousel-dots]") || root.querySelector(".hb-carousel__dots");
        if (!dotsEl) {
          dotsEl = document.createElement("ol");
          dotsEl.className = "hb-carousel__dots";
          track.parentNode.insertBefore(dotsEl, track.nextSibling);
        }
      }
      var key = slides.length + ":" + stops.length;
      if (key === dotsKey) return;
      dotsKey = key;
      var tpl = root.getAttribute("data-dot-label") || "Go to slide {n}";
      dotsEl.innerHTML = "";
      dots = stops.map(function (stop, i) {
        var li = document.createElement("li");
        var b = document.createElement("button");
        b.type = "button";
        b.className = "hb-carousel__dot";
        b.setAttribute("aria-label", fmt(tpl, stop.slide + 1, slides.length));
        b.addEventListener("click", function () {
          interacted();
          goTo(i);
        });
        li.appendChild(b);
        dotsEl.appendChild(li);
        return b;
      });
      dotsEl.hidden = stops.length < 2;
    }

    function render() {
      dots.forEach(function (d, i) {
        if (i === active) d.setAttribute("aria-current", "true");
        else d.removeAttribute("aria-current");
      });
      root.setAttribute("data-hb-carousel-index", String(active));
    }

    // ---- Movement -----------------------------------------------------
    function settle(fn) {
      var done = false;
      function finish() {
        if (done) return;
        done = true;
        track.removeEventListener("scrollend", finish);
        fn();
      }
      if ("onscrollend" in window) track.addEventListener("scrollend", finish);
      setTimeout(finish, reducedMotion() ? 50 : 900);
    }

    function goTo(i) {
      if (!stops.length) return;
      i = Math.max(0, Math.min(stops.length - 1, i));
      active = i;
      lockTarget = i;
      lockUntil = Date.now() + 1000;
      render();
      track.scrollTo({ left: stops[i].left, behavior: reducedMotion() ? "auto" : "smooth" });
      settle(function () {
        if (lockTarget === i) lockUntil = 0;
      });
    }

    function step(delta) {
      var n = stops.length;
      goTo((active + delta + n) % n); // prev/next and arrows wrap, like autoplay
    }

    function sync() {
      ticking = false;
      if (Date.now() < lockUntil) return;
      var i = nearest(track.scrollLeft);
      if (i !== active) {
        active = i;
        render();
      }
    }

    // ---- Autoplay -----------------------------------------------------
    var toggle = root.querySelector("[data-hb-carousel-toggle]");
    var stopped = false; // explicit pause via the toggle button

    function playing() {
      if (!interval || stopped || stops.length < 2 || reducedMotion()) return false;
      for (var k in paused) if (paused[k]) return false;
      return true;
    }

    function schedule() {
      clearTimeout(timer);
      timer = null;
      var on = playing();
      root.setAttribute("data-hb-carousel-playing", on ? "true" : "false");
      if (!on) return;
      var wait = Math.max(interval, resumeAt - Date.now());
      timer = setTimeout(function () {
        if (!playing()) return;
        goTo(active + 1 >= stops.length ? 0 : active + 1);
        schedule();
      }, wait);
    }

    function pause(reason) {
      paused[reason] = true;
      schedule();
    }

    function resume(reason) {
      paused[reason] = false;
      schedule();
    }

    function interacted() {
      resumeAt = Date.now() + resumeDelay;
      lockUntil = 0;
      schedule();
    }

    if (toggle) {
      if (!interval) toggle.hidden = true;
      var syncToggle = function () {
        toggle.setAttribute("aria-pressed", stopped ? "true" : "false");
        var label = root.getAttribute(stopped ? "data-play-label" : "data-pause-label");
        if (label) toggle.setAttribute("aria-label", label);
      };
      syncToggle();
      toggle.addEventListener("click", function () {
        stopped = !stopped;
        syncToggle();
        schedule();
      });
    }

    // ---- Events -------------------------------------------------------
    track.addEventListener("scroll", function () {
      if (ticking) return;
      ticking = true;
      requestAnimationFrame(sync);
    }, { passive: true });

    root.addEventListener("mouseenter", function () { pause("hover"); });
    root.addEventListener("mouseleave", function () {
      paused.hover = false;
      interacted();
    });
    root.addEventListener("focusin", function (e) {
      // Keyboard focus stops rotation (WCAG 2.2.2); a mouse click on a
      // dot leaves focus there but is covered by hover instead.
      if (focusVisible(e.target)) pause("focus");
    });
    root.addEventListener("focusout", function (e) {
      if (!root.contains(e.relatedTarget)) {
        paused.focus = false;
        interacted();
      }
    });
    track.addEventListener("touchstart", function () {
      lockUntil = 0;
      pause("touch");
    }, { passive: true });
    function touchEnd() {
      paused.touch = false;
      interacted();
    }
    track.addEventListener("touchend", touchEnd, { passive: true });
    track.addEventListener("touchcancel", touchEnd, { passive: true });
    track.addEventListener("wheel", function () {
      lockUntil = 0;
      interacted();
    }, { passive: true });

    // Mouse drag. Touch and pen keep native scrolling + snap; only a
    // mouse needs help, since a desktop scroller cannot be dragged.
    track.addEventListener("pointerdown", function (e) {
      if (e.pointerType !== "mouse" || e.button !== 0) return;
      if (e.target.closest && e.target.closest("input, textarea, select, button, label, [contenteditable]")) return;
      drag = { id: e.pointerId, x: e.clientX, left: track.scrollLeft, stop: active, moved: false };
    });
    track.addEventListener("pointermove", function (e) {
      if (!drag || e.pointerId !== drag.id) return;
      var dx = e.clientX - drag.x;
      if (!drag.moved) {
        if (Math.abs(dx) < DRAG_THRESHOLD) return;
        drag.moved = true;
        lockUntil = 0;
        pause("drag");
        root.classList.add("is-dragging");
        if (window.getSelection) window.getSelection().removeAllRanges();
        try {
          track.setPointerCapture(drag.id);
        } catch (err) {}
      }
      e.preventDefault();
      track.scrollLeft = drag.left - dx;
    });
    function endDrag(e) {
      if (!drag || e.pointerId !== drag.id) return;
      var d = drag;
      drag = null;
      if (!d.moved) return;
      try {
        track.releasePointerCapture(d.id);
      } catch (err) {}
      suppressClick = true;
      setTimeout(function () { suppressClick = false; }, 300);
      // A flick past ~15% of the viewport moves at least one stop in
      // the drag direction even if it did not cross the halfway point.
      var dx = e.clientX - d.x;
      var target = nearest(track.scrollLeft);
      var flick = Math.min(80, track.clientWidth * 0.15);
      if (target === d.stop && Math.abs(dx) > flick) target = d.stop + (dx < 0 ? 1 : -1);
      paused.drag = false;
      interacted();
      goTo(target);
      // Snap stays off until the smooth scroll lands; re-enabling it
      // mid-flight makes some engines jump to the nearest snap point.
      settle(function () {
        if (!drag) root.classList.remove("is-dragging");
      });
    }
    track.addEventListener("pointerup", endDrag);
    track.addEventListener("pointercancel", endDrag);
    // A drag must not also follow the link / fire the click under it.
    track.addEventListener("click", function (e) {
      if (!suppressClick) return;
      suppressClick = false;
      e.preventDefault();
      e.stopPropagation();
    }, true);
    track.addEventListener("dragstart", function (e) { e.preventDefault(); });

    root.addEventListener("keydown", function (e) {
      if (e.altKey || e.ctrlKey || e.metaKey || isTypingTarget(e.target)) return;
      var key = e.key;
      if (key === "ArrowRight") step(1);
      else if (key === "ArrowLeft") step(-1);
      else if (key === "Home") goTo(0);
      else if (key === "End") goTo(stops.length - 1);
      else return;
      e.preventDefault();
      interacted();
      if (dots.indexOf(e.target) >= 0 && dots[active]) dots[active].focus();
    });

    var prev = root.querySelector("[data-hb-carousel-prev]");
    var next = root.querySelector("[data-hb-carousel-next]");
    if (prev) prev.addEventListener("click", function () { interacted(); step(-1); });
    if (next) next.addEventListener("click", function () { interacted(); step(1); });

    document.addEventListener("visibilitychange", function () {
      if (document.hidden) pause("hidden");
      else resume("hidden");
    });
    if (window.IntersectionObserver) {
      new IntersectionObserver(function (entries) {
        if (entries[entries.length - 1].isIntersecting) resume("offscreen");
        else pause("offscreen");
      }).observe(root);
    }
    onMotionChange(schedule);

    function relayout() {
      labelSlides();
      measure();
      buildDots();
      var single = stops.length < 2;
      if (prev) prev.hidden = single;
      if (next) next.hidden = single;
      if (Date.now() >= lockUntil) active = nearest(track.scrollLeft);
      render();
      schedule();
    }
    if (window.ResizeObserver) new ResizeObserver(relayout).observe(track);
    else window.addEventListener("resize", relayout);
    if (window.MutationObserver) new MutationObserver(relayout).observe(track, { childList: true });

    relayout();
    root.setAttribute("data-hb-carousel-ready", "");

    self.goTo = function (i) { interacted(); goTo(i); };
    self.next = function () { interacted(); step(1); };
    self.prev = function () { interacted(); step(-1); };
  }

  function init(root) {
    if (!root || root.hbCarousel) return root && root.hbCarousel;
    root.hbCarousel = new Carousel(root);
    return root.hbCarousel;
  }

  function initAll(scope) {
    var list = (scope || document).querySelectorAll("[data-hb-carousel]");
    for (var i = 0; i < list.length; i++) init(list[i]);
  }

  window.hbCarousel = { init: init, initAll: initAll };
  initAll(document);
})();
