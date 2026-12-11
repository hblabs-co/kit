# kit

[![ci](https://github.com/hblabs-co/kit/actions/workflows/ci.yml/badge.svg)](https://github.com/hblabs-co/kit/actions/workflows/ci.yml)
![core coverage](https://img.shields.io/endpoint?url=https://raw.githubusercontent.com/hblabs-co/kit/badges/coverage-core.json)
![web coverage](https://img.shields.io/endpoint?url=https://raw.githubusercontent.com/hblabs-co/kit/badges/coverage-web.json)
![natsx coverage](https://img.shields.io/endpoint?url=https://raw.githubusercontent.com/hblabs-co/kit/badges/coverage-natsx.json)
![mongo coverage](https://img.shields.io/endpoint?url=https://raw.githubusercontent.com/hblabs-co/kit/badges/coverage-mongo.json)
![objectstore coverage](https://img.shields.io/endpoint?url=https://raw.githubusercontent.com/hblabs-co/kit/badges/coverage-objectstore.json)
![observability coverage](https://img.shields.io/endpoint?url=https://raw.githubusercontent.com/hblabs-co/kit/badges/coverage-observability.json)
![mail coverage](https://img.shields.io/endpoint?url=https://raw.githubusercontent.com/hblabs-co/kit/badges/coverage-mail.json)

The shared Go base of HB Labs: one repository, one Go module per area, each
versioned on its own. Apps import tagged versions instead of copying the code.

## Modules

| Module (import path prefix) | What it is | External dependencies |
|---|---|---|
| `github.com/hblabs-co/kit/core` | The foundation every service uses: `log` (slog wrapper), `system` (boot, lifecycle, HTTP server, build info and `VersionLess`, `Loop` / `Closer` module adapters), `localtime` (de/en/es month and weekday names, localized date/time strings), `envcfg` (typed env readers), `httpx` (access log, request id, client IP, SSE, JSON responses, service token, `BearerToken`, `LimitBody`, `URLUnder`, `RedirectWith`, `DoJSON`, `RetryAfter`, `RedactURL`), `secheaders` (incl. opt-in `FrameAncestors` for same-origin framing), `clientmeta`, `ids` (public ids, ULID, slugs), `jwt`, `periodic` (tickers, batcher), `ratelimit` (per-key token bucket with bans and a pluggable ban store), `fswatch`, `banner`, `datasources` (key/value interface + memory backend), `bus` (publish/subscribe contract for live events between replicas; `membus` driver, `bustest` conformance suite), `docstore` (document-store contract with queries, optimistic `Update`, TTLs and a fixed-width `Time`; `memstore` and `filestore` drivers, `storetest` conformance suite, `migrate` to copy between drivers), `secret` (envelope encryption with a master key, token hashing, random tokens), `jsonapi` (coded JSON error envelope, body decoding with a limit, list envelope, cursor paging), `outbox` (bounded send queue with volatile/buffered/critical frames for a connection that may be down), `syncx` (`KeyedMutex`, `TTLSet`), `backoff` (exponential retry delays with jitter), `fsx` (`WriteFileAtomic`), `textx` (`Truncate`, `FirstLine`, `Fields`), `sysusage` (CPU and memory use of the container, the machine or the process), `dockerx` (the few Docker Engine calls a supervisor needs, over the unix socket: inspect, pull with progress, create, start, stop, remove; registry login from a client config), `sse` (generic `Broker[T]` for server-sent events with per-client buffers and filters), `github` (GitHub REST client for github.com, ghe.com and GHES; pull request URL parsing; pull request search; the repositories a token reaches), `oauthx` (PKCE, OAuth2 token endpoint client, unverified JWT claim), `msgraph` (Microsoft Graph JSON client), `constants` (generic env keys, header/cookie names, content types, probe paths) | godotenv, go-nanoid, ulid, fsnotify, golang-jwt, x/time |
| `github.com/hblabs-co/kit/web` | The landing framework: `site` (composition root + landing helpers), `render` (file-based pages, i18n, SEO files, OG images, asset fingerprinting, dev hot reload), `uikit` (shared design system assets, icons incl. vendored Lucide, carousel, share row, icon picker, icon motion, HB Labs credits), `siteurl`, `siteassets`, `siteinfo`, `langpick` (Accept-Language negotiation incl. Chinese scripts, endonyms), `compress` (brotli/gzip response middleware), `media` (responsive-image manifest incl. `Merge`, `<picture>` rendering with an optional `data-tone` from `EdgeTone`, immutable media handler; `media/encode`: decode JPEG/PNG/WebP/HEIC with limits + orientation (EXIF, HEIF irot/imir), width ladder, LQIP, share card behind an `Encoder` — `Exec` runs cwebp/avifenc, `media/encode/webpgo` is a cgo-free WebP encoder for servers, build with `-tags nodynamic`), `ghrelease` (cached GitHub latest-release resolver + download redirect), `csrf` (double-submit cookie), `adminauth` (signed admin session cookie, secret-link and enumeration-safe magic-link login, accounts with argon2id passwords, passkeys (WebAuthn) and one-time setup links, `Require` middleware), `oauthsrv` (OAuth 2.1 authorization server for letting MCP clients act for signed-in users: RFC 8414 metadata, dynamic client registration, code + PKCE S256, rotating refresh tokens, revocation, resource indicators; the app keeps its login and renders the consent page), `contactform` (mail-forwarding contact form with CSRF, honeypot, rate limit), and the request rules engine under `rules/{engine,rules,dev}` | expr, otel, x/image, yaml, brotli, gen2brain/h265 (pure-Go HEIC decoder, `media/encode`), gen2brain/webp (only `media/encode/webpgo`) |
| `github.com/hblabs-co/kit/natsx` | NATS / JetStream bus: connect, ensure streams, durable subscribe with backoff, publish with message id, core-NATS fan-out (`PublishCore`, `SubscribeCore`), `natsbus` (the core-NATS driver of `core/bus`) | nats.go |
| `github.com/hblabs-co/kit/mongo` | MongoDB wrapper (`Open`, `Module`, key/value datasource), duplicate-key helpers, declarative index manifests (`IndexSpec`, `Reconcile`, `FindSpec`, `ValidateManifest`), `mongostore` (the MongoDB driver of `core/docstore`; indexes passed as options) | mongo-driver v2 |
| `github.com/hblabs-co/kit/objectstore` | MinIO / S3 client wrapper: bucket setup, `Put` / `Get`, `List`, `Stat`, `Delete`, server-side `Copy`, `ErrNotFound` | minio-go |
| `github.com/hblabs-co/kit/ptyx` | PTY session manager: start shells on a pseudo terminal, raw bytes in and out through callbacks, resize, session limit, hang up and kill by process group (Unix only) | creack/pty |
| `github.com/hblabs-co/kit/observability` | Prometheus metrics, OTLP tracing, `Healthz` / `Liveness` handlers | prometheus, otel |
| `github.com/hblabs-co/kit/mail` | `scaleway`: Scaleway Transactional Email client (send, typed API errors, retryability, extra headers) and `Notifier` (fixed sender → fixed recipient, plain text, Reply-To). The client reads no environment; `NotifierFromEnv` reads `HB_SCALEWAY_SECRET_KEY`, `HB_SCALEWAY_PROJECT_ID`, `HB_SCALEWAY_REGION`, `HB_MAIL_FROM`, `HB_MAIL_FROM_NAME` | none |

Every module except `mail` and `ptyx` depends on `core`; nothing else depends on anything
else, so an app that only needs NATS does not compile Mongo or the web
framework.

What is deliberately **not** here: anything that names one product. Service
names, Mongo collection names, a product's env keys, data models, auth flows
tied to a data model. Those stay in the app.

## Using a module

```sh
go get github.com/hblabs-co/kit/core@v0.16.0
go get github.com/hblabs-co/kit/web@v0.8.1
go mod tidy
```

```go
import (
	"github.com/hblabs-co/kit/core/constants"
	"github.com/hblabs-co/kit/core/log"
	"github.com/hblabs-co/kit/core/system"
	"github.com/hblabs-co/kit/web/site"
)
```

The build-info ldflags target is `github.com/hblabs-co/kit/core/system`:

```sh
go build -ldflags "-X github.com/hblabs-co/kit/core/system.buildVersion=v1.2.3 \
                   -X github.com/hblabs-co/kit/core/system.buildTime=2026-11-21T10:00:00Z" .
```

With that, `main` needs no version variable of its own. `system.Version()`
reads the stamp (ldflags, then `HB_BUILD_VERSION`) and also works before
`Boot`; `system.VersionOr(system.DevVersion)` gives unstamped binaries a
fallback; `system.HandleVersionArg(serviceName)` is the `version` / `-v` /
`--version` subcommand:

```go
func main() {
	if system.HandleVersionArg(serviceName) {
		return
	}
	ctx := system.Boot(system.BootOptions(serviceName))
	…
}
```

The modules are public: `go get`, CI and Docker builds need no credentials.

### Working on the kit and an app at the same time

Do not commit a `replace` or a `go.work` that points at a sibling checkout.
Use an uncommitted workspace instead:

```sh
cd ~/code/my-app
go work init . ../kit/core ../kit/web      # go.work stays out of git
export HB_KIT_DIR=../kit                   # uikit assets + rules catalog hot-reload from the checkout
go run .
```

`HB_KIT_DIR` (`constants.EnvKitDir`) is dev-only: with it, `uikit.DevFS` and
the rules code-watch read the kit's files from disk; without it they use the
embedded copies.

## web/uikit components

`web/uikit` is mounted by a site as `ExtraStatic: map[string]fs.FS{"uikit": uikit.FS}`,
so its files are at `/static/uikit/...` and fingerprinted by `{{ asset "uikit/..." }}`.
The carousel, the share row, the credits and the icon picker are standalone: include their CSS + JS
with or without `tokens.css`. Every value reads a component property
(`--hb-carousel-*`, `--hb-share-*`, `--hb-credits-*`, `--hb-icon-picker-*`), then the `--hb-*` token, then
a plain fallback, so a site without the design tokens themes them by
setting those properties alone.

### Carousel

```html
<link rel="stylesheet" href="{{ asset "uikit/css/carousel.css" }}">

<section class="hb-carousel" data-hb-carousel data-autoplay="5000" aria-label="Reviews">
  <ul class="hb-carousel__track">
    <li class="hb-carousel__slide">…</li>
    <li class="hb-carousel__slide">…</li>
    <li class="hb-carousel__slide">…</li>
  </ul>
  <!-- optional: prev/next (no buttons = dots, drag, swipe, keys only) -->
  <button type="button" class="hb-carousel__nav hb-carousel__nav--prev" data-hb-carousel-prev aria-label="Previous">‹</button>
  <button type="button" class="hb-carousel__nav hb-carousel__nav--next" data-hb-carousel-next aria-label="Next">›</button>
  <!-- optional: where the dots go; created after the track when missing -->
  <ol class="hb-carousel__dots"></ol>
</section>

<script src="{{ asset "uikit/js/public/carousel.js" }}" defer></script>
```

- Without JS it is a horizontally scrollable, snapping list (scrollbar
  visible, dots and buttons hidden).
- Every element child of the track is a slide. There is one dot per
  reachable snap position, so with three slides per view and five slides
  there are three dots. The active dot stretches into a pill.
- Autoplay (`data-autoplay` ms, off when absent) loops forever: after
  the last position it smooth-scrolls back to the first. That is a
  rewind, not a clone-based loop. Cloned slides duplicate focusable
  links and ids, make screen readers count phantom slides, and fight
  native touch momentum. Prev/next and the arrow keys wrap the same
  way.
- Autoplay pauses on hover, on keyboard focus inside, while
  dragging or touching, when the tab is hidden, and when the carousel
  is off screen. It never runs under `prefers-reduced-motion`. After
  an interaction it waits `data-resume` ms (default 2 × autoplay).
  An optional `<button data-hb-carousel-toggle>` is a play/pause switch
  (`aria-pressed`, labels from `data-pause-label` / `data-play-label`).
- Input: dots, mouse drag (snaps by direction, the click after a drag
  is suppressed), native touch swipe, and ←/→/Home/End while focus is
  inside (the track is focusable).
- ARIA: `role="region"` + `aria-roledescription="carousel"` on the
  root, slides are `role="group"` labelled `"{n} of {total}"`, and dots are
  buttons labelled `"Go to slide {n}"` with `aria-current`. Translate
  with `data-slide-label`, `data-dot-label`, `data-roledescription`,
  `data-slide-roledescription`.
- `data-dots="false"` turns the dots off. For content inserted later,
  call `window.hbCarousel.initAll(el)` (it is idempotent).
- State hooks for styling: `[data-hb-carousel-ready]`,
  `[data-hb-carousel-index="n"]`, `[data-hb-carousel-playing]`, `.is-dragging`.

Theming properties (default in parentheses): `--hb-carousel-per-view`
(1), `--hb-carousel-slide-size` (derived from per-view),
`--hb-carousel-gap` (16px), `--hb-carousel-padding-inline` (0),
`--hb-carousel-padding-block` (4px), `--hb-carousel-snap-align`
(start), `--hb-carousel-dot` (`--hb-ink-3`), `--hb-carousel-dot-hover`,
`--hb-carousel-dot-active` (`--hb-accent`), `--hb-carousel-dot-size`
(8px), `--hb-carousel-dot-active-width` (24px), `--hb-carousel-dot-gap`,
`--hb-carousel-dots-margin`, `--hb-carousel-duration` (320ms),
`--hb-carousel-ease`, `--hb-carousel-focus`, `--hb-carousel-nav-size`
(40px), `--hb-carousel-nav-bg`, `--hb-carousel-nav-bg-hover`,
`--hb-carousel-nav-fg`, `--hb-carousel-nav-border`,
`--hb-carousel-nav-shadow`, `--hb-carousel-nav-top` (50%),
`--hb-carousel-nav-inset` (8px).

### Share

```go
// in a site helper (labels translated per page language)
uikit.Share(uikit.ShareOptions{
    URL:    canonicalURL,          // required
    Title:  "Disco Bingo · Sa 19.12.",
    Native: true,                  // "More…" button where navigator.share exists
    // Telegram: true, Email: true, Compact: true, Class: "event-share",
    Labels: uikit.ShareLabels{Group: "Teilen", WhatsApp: "Per WhatsApp teilen",
        Copy: "Link kopieren", Copied: "Link kopiert", More: "Mehr …"},
})
```

```html
<link rel="stylesheet" href="{{ asset "uikit/css/share.css" }}">
{{ share … }}  <!-- the template.HTML from uikit.Share -->
<script src="{{ asset "uikit/js/public/copy.js" }}" defer></script>  <!-- window.hbCopy, before share.js -->
<script src="{{ asset "uikit/js/public/share.js" }}" defer></script>
```

- Markup contract (`uikit.Share` renders it; hand-written markup works
  the same, see the header of `js/public/share.js`): a
  `[data-hb-share]` root with `data-url` / `data-title` (optional
  `data-text`, `data-copied-ms`), `role="group"` + `aria-label`;
  `.hb-share__btn` links for WhatsApp (`https://wa.me/?text=Title%0AURL`),
  optional Telegram (`https://t.me/share/url?url=…&text=…`) and email
  (`mailto:?subject=…&body=…`); a `[data-hb-share-copy]` button with
  `data-copy-label` / `data-copied-label`; an optional
  `[data-hb-share-native] hidden` button; a `[data-hb-share-status]`
  live region. Texts are percent-encoded with `%20` (mailto clients do
  not decode `+`). `ShareOptions.WhatsAppShareURL()` /
  `TelegramShareURL()` / `EmailShareURL()` give the bare links.
- Without JS only the links show; nothing is loaded from WhatsApp or
  Telegram (plain outbound links, `target="_blank" rel="noopener"`).
  The script reveals the copy button (`window.hbCopy` from `copy.js`:
  Clipboard API, then a hidden textarea + `execCommand("copy")`; then
  `prompt()`) and the native
  button when `navigator.share` exists.
- Copied: the button gets `.is-copied` + `data-copied`, the link icon
  shrinks away and a check draws itself (`pathLength="1"`,
  `stroke-dashoffset` 1 → 0), the label reads `data-copied-label`, the
  status region announces it; all of it reverts after 2 s. Under
  `prefers-reduced-motion` the check simply appears. Events
  `hb-share:copied` / `hb-share:shared` bubble from the root.
  `window.hbShare.initAll(el)` enhances markup inserted later.
- `Compact: true` renders round icon-only buttons; the labels stay as
  screen-reader text and `title`.
- Brand glyphs: Lucide has no brand icons, so `uikit.ShareGlyphs`
  carries WhatsApp and Telegram from [Simple Icons](https://simpleicons.org)
  16.36.0 (CC0 1.0, path data verbatim). They are part of
  `uikit.AllIcons()` / `WithLucide`, so `{{ iconFilled "whatsapp" 20 }}`
  renders them in `currentColor`.

Theming properties (default in parentheses): `--hb-share-gap` (8px),
`--hb-share-height` (44px), `--hb-share-padding-inline` (16px),
`--hb-share-inner-gap`, `--hb-share-radius` (pill), `--hb-share-bg`
(transparent), `--hb-share-bg-hover`, `--hb-share-fg` (`--hb-ink-8`),
`--hb-share-fg-hover`, `--hb-share-border` (`--hb-line-strong`),
`--hb-share-border-hover`, `--hb-share-border-width` (1px),
`--hb-share-font`, `--hb-share-font-size` (.875rem),
`--hb-share-font-weight` (600), `--hb-share-letter-spacing`,
`--hb-share-text-transform`, `--hb-share-icon-size` (18px),
`--hb-share-whatsapp`, `--hb-share-telegram` (icon colors,
currentColor), `--hb-share-copied` and `--hb-share-copied-border`
(`--hb-success`), `--hb-share-focus` (`--hb-accent`),
`--hb-share-lift` (0), `--hb-share-shadow-hover`, `--hb-share-press`
(.97), `--hb-share-duration` (200ms), `--hb-share-check-duration`
(420ms), `--hb-share-ease`.

### Credits

The HB Labs credit for a site footer (and menu): the HB Labs mark,
"Crafted by [HB Labs SAS](https://hblabs.co/) · © 2026" and the build
stamp "Version v0.3.0 · veröffentlicht am 30.11.2026, 20:31:07 Uhr".

```go
// in a site helper, per page language
uikit.Credits(uikit.CreditsOptions{
    Lang:     lang,                    // "de" | "en" | "es" (else English)
    Build:    system.ReadBuildInfo(),  // HB_BUILD_VERSION / HB_BUILD_TIME
    Location: berlin,                  // time zone of the stamp; nil = UTC
    // Now: request time (year fallback), URL, Class, Labels: CreditsLabels{…}
})
```

```html
<link rel="stylesheet" href="{{ asset "uikit/css/credits.css" }}">
{{ credits … }}  <!-- the template.HTML from uikit.Credits -->
<script src="{{ asset "uikit/js/public/credits.js" }}" defer></script>
```

- Markup contract (see the header of `css/credits.css`): a
  `.hb-credits[data-hb-credits]` root, `.hb-credits__by` with the inline
  `.hb-credits__logo` SVG, "Crafted by" and the `.hb-credits__link`
  ("HB Labs SAS", `https://hblabs.co/<lang>/`, new tab), then
  `© <span data-hb-year>2026</span>`; `.hb-credits__build` with the
  version and a `<time datetime>`.
- "Crafted by" is the brand line and stays English in every language;
  `Labels` overrides it and the localized "Version" / "published"
  texts (built in for de, en, es).
- Year: rendered for `Now` (default `time.Now()`) in `Location`;
  `credits.js` sets every `[data-hb-year]` on the page (a site's own
  legal line can opt in) to `new Date().getFullYear()`.
- Build stamp: `uikit.NewBuildStamp(bi, lang, loc)` adds the `v` prefix
  and formats the time with `localtime.DateTimeSeconds` (core/localtime:
  de `30.11.2026, 20:31:07 Uhr`, es `30/11/2026, 20:31:07`, en
  `30 Nov 2026, 20:31:07`). An unstamped binary (empty version) hides
  the line.
- Logo: one inline copy of `brand/logo-mono-*.svg` in `currentColor`,
  `--hb-credits-logo` (#1b1e26) in light and `--hb-credits-logo-dark`
  (#f7f8fa) under `[data-theme="dark"]` (the theme toggle), or under
  `prefers-color-scheme: dark` when no `data-theme` is set. It turns
  slightly while the link is hovered (static under reduced motion).

Theming properties (default in parentheses): `--hb-credits-gap` (6px),
`--hb-credits-font-size` (.8125rem), `--hb-credits-fg` (`--hb-ink-6`),
`--hb-credits-strong` (link, `--hb-ink-9`), `--hb-credits-strong-weight`
(700), `--hb-credits-hover` (`--hb-accent`), `--hb-credits-focus`,
`--hb-credits-logo`, `--hb-credits-logo-dark`, `--hb-credits-logo-size`
(22px), `--hb-credits-logo-gap` (10px), `--hb-credits-logo-opacity`
(.85), `--hb-credits-logo-turn` (-8deg), `--hb-credits-duration`
(200ms), `--hb-credits-duration-logo` (320ms).

### Icon motion

`css/icon-motion.css` (CSS only, standalone) gives the inline icons
small per-icon animations. Wrap the icon in any element with
`data-hb-icon-motion="<icon name>"`, or let `uikit.MotionIcon` /
`{{ motionIcon "disc-3" 32 }}` render the wrapper:

```html
<link rel="stylesheet" href="{{ asset "uikit/css/icon-motion.css" }}">

<a class="card" href="…" data-hb-motion-host>
  <span class="card-icon" data-hb-icon-motion="disc-3" aria-hidden="true">{{ icon "disc-3" 28 }}</span>
  …
</a>
```

- Idle: a slow loop or an occasional gesture every few seconds.
  `data-hb-icon-motion-idle="off"` on the wrapper or an ancestor keeps
  the icon still until it is active.
- Active (stronger, continuous): while the wrapper is hovered, or while
  an ancestor with class `hb-motion-host` or `data-hb-motion-host` is
  hovered or holds focus.
- What moves: `disc` / `disc-2` / `disc-3` spin; `cassette-tape` reels
  turn in place; `sun` rays turn (core breathes when active);
  `lightbulb` flickers on and glows; `mic` / `mic-vocal` wobble like a
  singer; `sofa` bounces with squash and stretch; `piano` keys press
  left to right; `audio-lines` bars move as equalizer bands;
  `sparkles` twinkle; `music` / `eighth-note(s)` bob; `camera` shutters
  with a flash; `users` heads nod; `party-popper` kicks and pops
  confetti; `flower-2` and `drama` sway. Any other name (or an empty
  attribute) gets a small float.
- Parts move with `transform-box: fill-box` (or `view-box` for rays)
  and an explicit origin; only transform, opacity, fill-opacity and
  filter animate, inside the SVG, so there is no layout shift. Under
  `prefers-reduced-motion: reduce` every icon is static.

Theming properties (default in parentheses), on the wrapper or any
ancestor: `--hb-icon-motion-cycle` (5s, occasional gesture period),
`--hb-icon-motion-beat` (1.1s, active loop), `--hb-icon-motion-spin`
(9s), `--hb-icon-motion-spin-slow` (32s, sun rays),
`--hb-icon-motion-spin-hover` (1.2s), `--hb-icon-motion-eq` (1.8s),
`--hb-icon-motion-delay` (0s, stagger a grid),
`--hb-icon-motion-glow` (currentColor).

### Lucide icons

[Lucide](https://lucide.dev) 1.73.0 (ISC, `assets/icons/LICENSE-lucide.txt`)
is vendored next to the hand-curated `uikit.IconSet`:

- `uikit.LucideSet` (2,055 icons, same shape as `IconSet`),
  `uikit.LucideAliases` (304 deprecated names → current, e.g.
  `music` → `eighth-notes`), `uikit.LucideVersion`.
- `uikit.Icon` / `IconStroke` look in `IconSet` first, then Lucide. Every name
  that rendered before renders the same markup; Lucide only fills
  names that used to render nothing.
- Sites on `web/site` resolve `{{ icon }}` through `IconCatalog`. To
  opt in, pass the merged catalog instead of `IconSet`:

  ```go
  site.Options{IconCatalog: uikit.WithLucide(uikit.IconSet)} // or uikit.AllIcons()
  ```

  `WithLucide(base)` returns a new map of Lucide + aliases with `base`
  on top, so `base` wins on shared names (`users`, `calendar`, …).
- Regenerate or bump: edit `version` / `integrity` in
  `web/uikit/internal/gen/lucide/main.go`. Pick a release that is at
  least two weeks old. Then run `cd web/uikit && go generate ./...` (it
  downloads and sha512-verifies the npm tarball, standard library
  only). A test rebuilds the committed files from themselves, so hand
  edits fail CI.

Sizes: `lucide_data.go` 480 KB of source. `icons/lucide-index.json`
is 319 KB (62 KB gzip, 45 KB brotli) and `icons/lucide-sprite.svg` is
508 KB (97 KB gzip, 77 KB brotli). A binary that imports `uikit` grows
by about 1.4 MB.

### Icon picker

```html
<link rel="stylesheet" href="{{ asset "uikit/css/icon-picker.css" }}">

<label for="icon">Icon</label>
<input id="icon" type="hidden" name="icon" value="party-popper"
       data-hb-icon-picker
       data-index="{{ asset "uikit/icons/lucide-index.json" }}"
       data-sprite="{{ asset "uikit/icons/lucide-sprite.svg" }}">

<script src="{{ asset "uikit/js/public/icon-picker.js" }}" defer></script>
```

- The input (hidden or text; it stays in the form) becomes a button
  that shows the current icon and name, plus a clear button. The button
  opens a popover dialog with a search field and an icon grid. Picking
  an icon writes the Lucide name to the input and fires
  `input` + `change`.
- The index (names + Lucide tags) is fetched on first open and shared
  by all pickers on the page. Icons render with
  `<svg><use href="sprite#name">`, so the trigger shows the stored icon
  before the index is loaded. Deprecated names resolve through the
  index's aliases.
- Search: every word must appear in the name or the tags. Ranking is
  exact name, then name prefix, then name, then tags only. Input is
  debounced 120 ms. 120 results render per page ("Show more" or scroll
  to the end loads more). An empty query lists the current icon first.
- Keyboard: focus stays in the search field (combobox + listbox with
  `aria-activedescendant`). Arrows move through the grid, PageUp/PageDown
  move 4 rows, Enter picks, Escape closes and refocuses the trigger.
  Uses the native Popover API (light dismiss) and falls back to a
  positioned element with outside-click close.
- `required` on a text input: no clear button. An invalid submit marks
  the picker (`data-invalid`, `aria-invalid`) and focuses it.
- Options on the input: `data-label`, `data-placeholder`,
  `data-search-label`, `data-clear-label`, `data-empty-label`,
  `data-more-label`, `data-count-label="{n} icons"`,
  `data-loading-label`, `data-error-label`, `data-page-size` (120),
  `data-clearable="false"`. Without `data-index` / `data-sprite` the
  URLs are derived from the script's own URL, without a cache-buster.
  `window.hbIconPicker.initAll(el)` enhances inputs added later.

Theming properties: `--hb-icon-picker-bg`, `-fg`, `-muted`, `-border`,
`-hover`, `-accent`, `-accent-soft`, `-radius`, `-cell` (40px),
`-focus`, `-invalid`, `-height` (38px), `-width` (360px),
`-max-height` (288px), `-shadow`, `-name-font`.

## Versions and tags

- Each module has its own tags, prefixed with its directory:
  `core/v0.2.0`, `web/v0.2.0`, `natsx/v0.3.0`, … (Go requires that form for a
  module in a subdirectory).
- Semantic versioning. While the major version is 0 the API may still change:
  a **minor** bump (`v0.2.x` → `v0.3.0`) may break, a **patch** bump does not.
  From `v1` on, breaking changes need a `/v2` module path.
- A tag is never moved or reused. A bad release is fixed by a new patch
  version (and a `retract` line if it must not be used).

Current versions:

| Module | Version |
|---|---|
| `core` | `v0.16.0` |
| `web` | `v0.8.1` |
| `natsx` | `v0.4.0` |
| `mongo` | `v0.3.0` |
| `objectstore` | `v0.3.0` |
| `observability` | `v0.4.0` |
| `mail` | `v0.3.0` |
| `ptyx` | `v0.1.0` |

### Releasing

```sh
scripts/check.sh                       # gofmt, go mod tidy -diff, vet, race tests, every module
git tag -a web/v0.2.1 -m "web v0.2.1: <what changed>"
git push origin main web/v0.2.1
```

If a release of `core` is needed by another module, tag `core` first, then
raise `require github.com/hblabs-co/kit/core vX` in that module's `go.mod`,
run `go mod tidy` there and tag it too. Inside this repo the modules always
build against each other's working tree (the `replace ../core` lines, which Go
ignores when the module is consumed as a dependency).

## Development

```sh
scripts/check.sh            # everything CI runs
scripts/check.sh web        # one module
cd core && go test ./log/   # the usual
```

- `go.work` at the root lists all modules for editor / gopls support.
- CI (`.github/workflows/ci.yml`) runs gofmt, `go mod tidy -diff`, `go vet`
  and `go test -race` for each module.
- Add tests with the code. New or moved code is tested with the race detector.

## License

MIT, see [LICENSE](LICENSE).
