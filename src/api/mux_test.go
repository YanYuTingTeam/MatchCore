package api_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"matchcore/internal/config"
	"matchcore/src/api"
)

func TestHandbookRoutes(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "groups.yml"), []byte("groups:\n  solo: {method: redis, modes: [solo]}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	// A valid legacy-only deployment: these public routes must not use a datastore.
	cfg := config.Config{APIToken: strings.Repeat("x", 32), GroupsFile: "groups.yml", RedisPrefix: "test:"}
	h, _, err := api.New(t.Context(), cfg, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	client := srv.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	const slashRedirect = 0 // net/http may choose different redirect statuses across Go versions.
	for _, tc := range []struct {
		method, path string
		status       int
		contains     string
	}{
		{"GET", "/", 200, `href="/docs/"`},
		{"GET", "/docs", slashRedirect, ""},
		{"GET", "/docs/", 200, `id="game-api"`},
		{"HEAD", "/docs/", 200, ""},
		{"GET", "/docs/join.html", 200, "预留一个房间席位"},
		{"HEAD", "/docs/site.css", 200, ""},
		{"GET", "/docs/site.js", 200, "search-input"},
		{"POST", "/docs/join.html", 405, ""},
		{"GET", "/docs/unknown.html", 404, ""},
		{"GET", "/docs/sub/index.html", 404, ""},
		{"POST", "/docs/", 405, ""},
		{"GET", "/docs/other", 404, ""},
	} {
		t.Run(tc.method+tc.path, func(t *testing.T) {
			req, err := http.NewRequest(tc.method, srv.URL+tc.path, nil)
			if err != nil {
				t.Fatal(err)
			}
			res, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			if tc.status == slashRedirect {
				if res.StatusCode/100 != 3 || res.Header.Get("Location") != "/docs/" {
					t.Fatalf("unexpected redirect: HTTP %d, Location %q", res.StatusCode, res.Header.Get("Location"))
				}
				return
			}
			body, err := io.ReadAll(res.Body)
			if err != nil || res.StatusCode != tc.status || !strings.Contains(string(body), tc.contains) {
				t.Fatalf("unexpected response: HTTP %d, bytes %d, read error %v", res.StatusCode, len(body), err)
			}
			mime := "text/html; charset=utf-8"
			switch path.Ext(tc.path) {
			case ".css":
				mime = "text/css; charset=utf-8"
			case ".js":
				mime = "text/javascript; charset=utf-8"
			}
			if tc.status == 200 && (res.Header.Get("Content-Type") != mime || res.Header.Get("X-Content-Type-Options") != "nosniff") {
				t.Fatal("unexpected static response headers", res.Header)
			}
			if tc.method == "HEAD" && len(body) != 0 {
				t.Error("HEAD returned a body")
			}
		})
	}
}
