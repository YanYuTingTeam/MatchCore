package main

import (
	"bytes"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Check published pages as well as source templates: Go serves the published copy.
func TestPublishedDocs(t *testing.T) {
	dir := filepath.Join("..", "..", "public", "docs")
	pages := build()
	ids := map[string]map[string]bool{}
	idRE := regexp.MustCompile(`\sid="([^"]+)"`)
	refRE := regexp.MustCompile(`(?:href|src)="([^"]+)"`)
	lf := func(b []byte) []byte { return bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n")) }
	for name, page := range pages {
		got, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || !bytes.Equal(lf(got), lf(page)) {
			t.Errorf("%s not up to date; run go generate ./public", name)
		}
		ids[name] = map[string]bool{}
		for _, m := range idRE.FindAllSubmatch(page, -1) {
			k := string(m[1])
			if ids[name][k] {
				t.Errorf("%s repeats #%s", name, k)
			}
			ids[name][k] = true
		}
	}
	for name, page := range pages {
		for _, m := range refRE.FindAllSubmatch(page, -1) {
			u, err := url.Parse(string(m[1]))
			if err != nil {
				t.Fatal(err)
			}
			if u.IsAbs() {
				continue
			}
			target := u.Path
			if target == "" {
				target = name
			}
			if strings.HasSuffix(target, ".html") {
				if _, ok := pages[target]; !ok {
					t.Errorf("%s links to absent page %s", name, target)
				}
				if u.Fragment != "" && !ids[target][u.Fragment] {
					t.Errorf("%s: broken target %s#%s", name, target, u.Fragment)
				}
			} else if target != "site.css" && target != "site.js" {
				t.Errorf("%s: unexpected offline path %s", name, target)
			} else if _, err := os.Stat(filepath.Join(dir, target)); err != nil {
				t.Error(err)
			}
		}
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.html"))
	if err != nil || len(files) != len(pages) {
		t.Fatalf("expected %d published pages, found %d", len(pages), len(files))
	}
}

func TestEndpointExamples(t *testing.T) {
	eps := append(gameEndpoints(), otherEndpoints()...)
	counts := map[string]int{}
	seen := map[string]bool{}
	for _, e := range eps {
		key := e.Method + " " + e.Path
		if seen[key] {
			t.Errorf("duplicate %s", key)
		}
		seen[key] = true
		counts[e.Group]++
		if len(e.Request) == 0 || len(e.Output) == 0 || len(e.Response) == 0 || len(e.Notes) == 0 || len(e.Specific) == 0 {
			t.Errorf("incomplete endpoint %s", key)
		}
		for _, s := range append(append([]Sample{}, e.Request...), e.Response...) {
			if strings.HasPrefix(s.Language, "JSON") && !json.Valid([]byte(s.Text)) {
				t.Errorf("%s invalid JSON: %s", key, s.Label)
			}
		}
		if raw := errorExample(e); raw != "" && !json.Valid([]byte(raw)) {
			t.Errorf("%s invalid error example", key)
		}
	}
	if counts[publicGroup] != 4 || counts[legacyGroup] != 3 || len(eps) != 20 {
		t.Fatalf("unexpected API coverage: %v", counts)
	}
}
