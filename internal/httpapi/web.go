package httpapi

import (
	"bytes"
	"compress/gzip"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
)

// V2.0-C C10: the embedded frontend (web/embed.go). Paths outside /api,
// /healthz and /readyz that are not an asset of the build get the SPA
// index (client routes). Assets under /assets/ are content hashed and
// immutable; the index is never cached. The page CSP allows only this
// origin: no CDN, no external font, no inline script.
const webCSP = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; connect-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

// serveWeb answers r from the frontend build; false when it is not a
// frontend request (the caller answers 404 as before).
func (s *Server) serveWeb(w http.ResponseWriter, r *http.Request) bool {
	if s.deps.Web == nil || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
		return false
	}
	p := r.URL.Path
	if strings.HasPrefix(p, "/api/") || p == "/api" {
		return false
	}
	name := strings.TrimPrefix(path.Clean(p), "/")
	if name == "" || name == "." {
		name = "index.html"
	}
	body, err := fs.ReadFile(s.deps.Web, name)
	if err != nil || strings.HasPrefix(name, ".") {
		if strings.HasPrefix(p, "/assets/") || path.Ext(name) != "" {
			return false // a missing asset is a 404, never the index
		}
		name = "index.html"
		if body, err = fs.ReadFile(s.deps.Web, name); err != nil {
			return false
		}
	}
	h := w.Header()
	h.Set("Content-Security-Policy", webCSP)
	if strings.HasPrefix(name, "assets/") {
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		h.Set("Cache-Control", "no-store")
	}
	ct := mime.TypeByExtension(path.Ext(name))
	if ct == "" {
		ct = "application/octet-stream"
	}
	h.Set("Content-Type", ct)
	h.Add("Vary", "Accept-Encoding")
	if acceptsGzip(r.Header.Values("Accept-Encoding")) {
		if z := s.zipped(name, body); z != nil {
			h.Set("Content-Encoding", "gzip")
			body = z
		}
	}
	h.Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(body)
	}
	return true
}

// zipText are the files that get smaller; pictures and fonts are packed
// already.
var zipText = map[string]bool{".html": true, ".js": true, ".css": true, ".svg": true, ".json": true, ".webmanifest": true}

// zipped returns a file of the build compressed, or nil when that does not
// pay. The build never changes, so every file is compressed once.
func (s *Server) zipped(name string, body []byte) []byte {
	if !zipText[path.Ext(name)] || len(body) < 1024 {
		return nil
	}
	once, _ := s.webZip.LoadOrStore(name, sync.OnceValue(func() []byte {
		var b bytes.Buffer
		z, _ := gzip.NewWriterLevel(&b, gzip.BestCompression)
		if _, err := z.Write(body); err != nil || z.Close() != nil || b.Len() >= len(body) {
			return nil
		}
		return b.Bytes()
	}))
	return once.(func() []byte)()
}

// acceptsGzip reads Accept-Encoding: gzip or *, unless refused with q=0.
func acceptsGzip(accept []string) bool {
	rest := false
	for _, one := range strings.Split(strings.Join(accept, ","), ",") {
		coding, params, _ := strings.Cut(one, ";")
		q := 1.0
		if v, ok := strings.CutPrefix(strings.ReplaceAll(strings.ToLower(params), " ", ""), "q="); ok {
			q, _ = strconv.ParseFloat(v, 64)
		}
		switch strings.ToLower(strings.TrimSpace(coding)) {
		case "gzip":
			return q > 0
		case "*":
			rest = q > 0
		}
	}
	return rest
}
