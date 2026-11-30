// Command lucide regenerates the vendored Lucide icon catalog of
// package uikit from the pinned lucide-static npm tarball:
//
//	web/uikit/lucide_data.go                  LucideVersion, LucideSet, LucideAliases
//	web/uikit/assets/icons/lucide-index.json  [name, tags] search index for the icon picker
//	web/uikit/assets/icons/lucide-sprite.svg  <symbol id=name> sprite for <use href>
//	web/uikit/assets/icons/LICENSE-lucide.txt the ISC license shipped in the tarball
//
// Run it from web/uikit (that is what `go generate` does):
//
//	go generate ./...                    # downloads the pinned tarball, verifies sha512
//	go run ./internal/gen/lucide -tgz f  # offline, from an already downloaded tarball
//
// To bump Lucide: change version and integrity below (from
// https://registry.npmjs.org/lucide-static, a release at least two
// weeks old), regenerate, review the diff, run scripts/check.sh.
//
// Only the standard library is used, so the generator adds nothing to
// the web module's dependencies.
package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

const (
	version   = "1.73.0" // published 2026-11-14
	integrity = "sha512-/FfzdRThAPnDVMk643pzENqYUnxudEON/fyOdh31ZiPiw/seE9VoYeIJPRDTCLDNtnF+5pK6CNwf6IkQMfrJ5w=="
	tarball   = "https://registry.npmjs.org/lucide-static/-/lucide-static-" + version + ".tgz"
)

func main() {
	tgz := flag.String("tgz", "", "read this lucide-static tarball instead of downloading it")
	out := flag.String("out", ".", "web/uikit directory to write into")
	flag.Parse()

	raw, err := readTarball(*tgz)
	if err != nil {
		log.Fatal(err)
	}
	if err := verify(raw); err != nil {
		log.Fatal(err)
	}
	src, err := parseTarball(raw)
	if err != nil {
		log.Fatal(err)
	}
	o, err := Build(src)
	if err != nil {
		log.Fatal(err)
	}
	files := map[string][]byte{
		"lucide_data.go":                  o.GoSource,
		"assets/icons/lucide-index.json":  o.Index,
		"assets/icons/lucide-sprite.svg":  o.Sprite,
		"assets/icons/LICENSE-lucide.txt": o.License,
	}
	for name, body := range files {
		p := filepath.Join(*out, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			log.Fatal(err)
		}
		if err := os.WriteFile(p, body, 0o644); err != nil {
			log.Fatal(err)
		}
		fmt.Printf("%-34s %8d bytes\n", name, len(body))
	}
	fmt.Printf("lucide %s: %d icons, %d aliases\n", src.Version, len(src.Icons), len(src.Aliases))
}

func readTarball(file string) ([]byte, error) {
	if file != "" {
		return os.ReadFile(file)
	}
	c := &http.Client{Timeout: 2 * time.Minute}
	resp, err := c.Get(tarball)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: %s", tarball, resp.Status)
	}
	return io.ReadAll(resp.Body)
}

// verify checks the npm "integrity" (SRI sha512) of the tarball so a
// regenerated catalog provably comes from the pinned release.
func verify(raw []byte) error {
	sum := sha512.Sum512(raw)
	got := "sha512-" + base64.StdEncoding.EncodeToString(sum[:])
	if got != integrity {
		return fmt.Errorf("lucide-static %s integrity mismatch: got %s", version, got)
	}
	return nil
}

// parseTarball reads package/{package.json,tags.json,LICENSE,icons/*.svg}.
// tags.json lists exactly the canonical icons; every other file under
// icons/ is a deprecated alias whose body equals one canonical icon.
func parseTarball(raw []byte) (Source, error) {
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return Source{}, err
	}
	tr := tar.NewReader(gz)
	svgs := map[string][]byte{}
	var tagsJSON, pkgJSON, license []byte
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return Source{}, err
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		name := path.Clean(h.Name)
		var dst *[]byte
		switch {
		case name == "package/tags.json":
			dst = &tagsJSON
		case name == "package/package.json":
			dst = &pkgJSON
		case name == "package/LICENSE":
			dst = &license
		case path.Dir(name) == "package/icons" && strings.HasSuffix(name, ".svg"):
			b, err := io.ReadAll(tr)
			if err != nil {
				return Source{}, err
			}
			svgs[strings.TrimSuffix(path.Base(name), ".svg")] = b
			continue
		default:
			continue
		}
		if *dst, err = io.ReadAll(tr); err != nil {
			return Source{}, err
		}
	}
	if tagsJSON == nil || pkgJSON == nil || license == nil {
		return Source{}, errors.New("tarball lacks tags.json, package.json or LICENSE")
	}
	var pkg struct{ Version string }
	if err := json.Unmarshal(pkgJSON, &pkg); err != nil {
		return Source{}, err
	}
	if pkg.Version != version {
		return Source{}, fmt.Errorf("tarball is lucide-static %s, want %s", pkg.Version, version)
	}
	var tags map[string][]string
	if err := json.Unmarshal(tagsJSON, &tags); err != nil {
		return Source{}, err
	}

	src := Source{Version: version, Aliases: map[string]string{}, License: license}
	byBody := map[string]string{}
	for name, t := range tags {
		svg, ok := svgs[name]
		if !ok {
			return Source{}, fmt.Errorf("icon %q in tags.json has no svg", name)
		}
		body, err := innerSVG(svg)
		if err != nil {
			return Source{}, fmt.Errorf("icon %q: %w", name, err)
		}
		src.Icons = append(src.Icons, Icon{Name: name, Body: body, Tags: t})
		if _, dup := byBody[body]; dup {
			// Two canonical icons with one body would make alias
			// resolution ambiguous; mark it and skip such aliases.
			byBody[body] = ""
		} else {
			byBody[body] = name
		}
	}
	for name, svg := range svgs {
		if _, canonical := tags[name]; canonical {
			continue
		}
		body, err := innerSVG(svg)
		if err != nil {
			return Source{}, fmt.Errorf("alias %q: %w", name, err)
		}
		if target := byBody[body]; target != "" {
			src.Aliases[name] = target
		} else {
			log.Printf("skipping alias %q: no unique canonical icon with the same body", name)
		}
	}
	return src, nil
}

// innerSVG re-serialises the children of the root <svg> compactly:
// attributes in source order, self-closing leaves, no whitespace.
func innerSVG(svg []byte) (string, error) {
	dec := xml.NewDecoder(bytes.NewReader(svg))
	var b strings.Builder
	depth := 0
	open := false // last written start tag still needs ">" or "/>"
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if depth == 1 {
				if t.Name.Local != "svg" {
					return "", fmt.Errorf("root element is <%s>", t.Name.Local)
				}
				continue
			}
			if open {
				b.WriteString(">")
			}
			b.WriteString("<" + t.Name.Local)
			for _, a := range t.Attr {
				if a.Name.Space == "xmlns" || a.Name.Local == "xmlns" {
					continue
				}
				fmt.Fprintf(&b, ` %s="%s"`, a.Name.Local, escapeAttr(a.Value))
			}
			open = true
		case xml.EndElement:
			if depth > 1 {
				if open {
					b.WriteString("/>")
				} else {
					b.WriteString("</" + t.Name.Local + ">")
				}
				open = false
			}
			depth--
		case xml.CharData:
			if depth > 1 && strings.TrimSpace(string(t)) != "" {
				return "", errors.New("unexpected text content")
			}
		}
	}
	if b.Len() == 0 {
		return "", errors.New("empty body")
	}
	return b.String(), nil
}

var attrEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")

func escapeAttr(s string) string { return attrEscaper.Replace(s) }
