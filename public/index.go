package public

import (
	"embed"
	"net/http"
	"strings"
)

//go:generate go run ../internal/docgen -out docs

//go:embed index.html
var index []byte

// Only the documentation's published assets—not the repository—are addressable.
//
//go:embed docs/*.html docs/*.css docs/*.js
var docs embed.FS

func Index(w http.ResponseWriter, r *http.Request) {
	writePage(w, "text/html; charset=utf-8", index)
}

func Docs(w http.ResponseWriter, r *http.Request) {
	name, ok := strings.CutPrefix(r.URL.Path, "/docs/")
	if !ok || strings.Contains(name, "/") {
		http.NotFound(w, r)
		return
	}
	if name == "" {
		name = "index.html"
	}
	var mime string
	switch {
	case strings.HasSuffix(name, ".html"):
		mime = "text/html; charset=utf-8"
	case name == "site.css":
		mime = "text/css; charset=utf-8"
	case name == "site.js":
		mime = "text/javascript; charset=utf-8"
	default:
		http.NotFound(w, r)
		return
	}
	page, err := docs.ReadFile("docs/" + name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	writePage(w, mime, page)
}

func writePage(w http.ResponseWriter, typ string, body []byte) {
	w.Header().Set("Content-Type", typ)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(body)
}
