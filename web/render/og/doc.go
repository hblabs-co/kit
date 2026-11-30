// Package og generates Open Graph cards on demand and caches them
// via a pluggable Storage so multiple pods don't redo the work.
//
// One Generator per service produces 1200x630 images from a Card.
// Three layouts:
//
//   - LayoutText (default): brand line, title, subtitle, accent bar.
//   - LayoutPhoto: Card.Photo cover-cropped (with an optional focal
//     point) beside the text (PhotoRight / PhotoLeft) or full-bleed
//     under a gradient scrim (PhotoFull). The photo is resolved by
//     ID through Options.Photos at render time; a missing photo
//     falls back to LayoutBrand. Encoded as JPEG.
//   - LayoutBrand: logo, eyebrow, large display title, subtitle and
//     meta lines on a flat background, with the theme's Mark in a
//     side panel. Encoded as PNG.
//
// NewTheme builds a Theme from TTF/OTF bytes (the site's brand
// fonts), a Palette and raster logo/mark images; text is wrapped
// with balanced lines, long words are broken and overflowing text
// ends in an ellipsis. Output is deterministic — same Card, theme
// and photo → identical bytes — so Generator.Key (a hash over the
// Card, a theme fingerprint and the render code version) doubles as
// the storage key and as the ETag. Two pods that race on first generation
// produce the same bytes, and Storage.PutIfAbsent keeps the write
// idempotent (`If-None-Match: *` on MinIO/S3, sync.Mutex for the
// in-memory dev store).
//
// Two-layer wiring:
//
//   - Generator → pure render. Pulls in golang.org/x/image fonts and
//     `image/png`; no I/O.
//   - Handler → cache-aside HTTP serving. A Resolver maps the request
//     to a Card; on storage hit it serves bytes; on miss it renders,
//     PutIfAbsents, then serves.
//
// In production Storage is the MinIO-backed implementation from
// packages/storageclient (TBD); URLs point at the CDN in front of
// MinIO so the og handler is bypassed entirely on warm cards. The
// in-process MemoryStorage is enough for local dev and tests.
//
// The render.Site auto-wiring (see render.Options.OG) registers the
// handler at /og/, exposes an `ogImage` template helper, and uses
// locale strings `og.<page>.title` / `og.<page>.subtitle` (with
// fallbacks to `site.title` / `site.description`) for content. A
// service that wants finer control bypasses the auto-wiring and
// constructs Generator + NewHandler directly.
package og
