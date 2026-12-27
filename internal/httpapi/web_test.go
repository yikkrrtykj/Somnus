package httpapi

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

// The files of the page go out compressed to a browser that can read them so,
// whole to any other, and pictures as they are.
func TestWebFilesAreCompressed(t *testing.T) {
	js := []byte(strings.Repeat("export const a = 1;\n", 500))
	png := bytes.Repeat([]byte{1, 2, 3, 4}, 1000)
	s := &Server{deps: Deps{Web: fstest.MapFS{
		"index.html":      {Data: []byte("<!doctype html>" + strings.Repeat("<p>x</p>", 300))},
		"assets/a.js":     {Data: js},
		"assets/a.png":    {Data: png},
		"assets/short.js": {Data: []byte("x")},
	}}}
	get := func(method, path, accept string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, nil)
		if accept != "" {
			r.Header.Set("Accept-Encoding", accept)
		}
		w := httptest.NewRecorder()
		if !s.serveWeb(w, r) {
			t.Fatalf("%s not served", path)
		}
		if w.Header().Get("Vary") != "Accept-Encoding" || w.Header().Get("Content-Security-Policy") != webCSP {
			t.Fatalf("%s headers = %v", path, w.Header())
		}
		return w
	}
	for i := range 2 { // the second time from what was kept
		w := get(http.MethodGet, "/assets/a.js", "br, gzip;q=0.8")
		if w.Header().Get("Content-Encoding") != "gzip" || w.Body.Len() >= len(js)/2 {
			t.Fatalf("read %d: %v, %d bytes", i, w.Header(), w.Body.Len())
		}
		z, err := gzip.NewReader(w.Body)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := io.ReadAll(z); err != nil || !bytes.Equal(got, js) {
			t.Fatalf("read %d: another file came out (%v)", i, err)
		}
	}
	for _, c := range []struct{ path, accept string }{{"/assets/a.js", ""}, {"/assets/a.js", "br"}, {"/assets/a.js", "gzip;q=0"}, {"/assets/a.js", "gzip; q=0, *"}, {"/assets/a.png", "gzip"}, {"/assets/short.js", "gzip"}} {
		if w := get(http.MethodGet, c.path, c.accept); w.Header().Get("Content-Encoding") != "" {
			t.Errorf("%s for %q came compressed", c.path, c.accept)
		}
	}
	if w := get(http.MethodGet, "/some/page", "*"); w.Header().Get("Content-Encoding") != "gzip" || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") {
		t.Errorf("a page address: %v", w.Header())
	}
	if w := get(http.MethodHead, "/assets/a.js", ""); w.Body.Len() != 0 || w.Header().Get("Content-Length") != "10000" {
		t.Errorf("HEAD: %v, %d bytes", w.Header(), w.Body.Len())
	}
}
