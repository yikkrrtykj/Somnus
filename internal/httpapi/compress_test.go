package httpapi

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A compressed stream says what the plain one says, and every frame can be
// read as soon as it was written.
func TestGzipStreamIsThePlainOne(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	pr, pw := io.Pipe()
	type frame struct {
		id, event string
		data      []byte
	}
	plain, zipped := &writeRecorder{h: http.Header{}}, &writeRecorder{h: http.Header{}}
	g := &gzipStream{}
	a := sseWriter{w: plain, rc: http.NewResponseController(plain), max: time.Second}
	b := sseWriter{w: zipped, rc: http.NewResponseController(zipped), max: time.Second, zip: g}
	got := make(chan []byte)
	want := make(chan int)
	go func() {
		defer close(got)
		z, err := gzip.NewReader(pr)
		if err != nil {
			t.Error(err)
			return
		}
		for n := range want {
			buf := make([]byte, n)
			if _, err := io.ReadFull(z, buf); err != nil {
				t.Error(err)
				return
			}
			got <- buf
		}
		// The end: its checksum is verified here.
		if rest, err := io.ReadAll(z); err != nil || len(rest) != 0 {
			t.Errorf("end: %d bytes, %v", len(rest), err)
		}
	}()
	_, _ = pw.Write(gzipHeader)
	for i := range 400 {
		f := frame{}
		if r.IntN(2) == 0 {
			f.id, f.event = "abcdef012345-1a2b3c4d-1-42", "domain"
		}
		switch r.IntN(5) {
		case 0:
		case 1:
			f.data = []byte{}
		case 2: // does not get smaller
			f.data = make([]byte, r.IntN(200_000))
			for j := range f.data {
				f.data[j] = byte(r.UintN(256))
			}
		default:
			f.data = []byte(strings.Repeat(`{"k":"v\u00e9"},`, r.IntN(1<<r.IntN(16))))
		}
		plain.writes, zipped.writes = nil, nil
		var packed func() []byte
		if r.IntN(2) == 0 {
			p := pack(f.data)
			packed = func() []byte { return p }
		}
		if i%10 == 0 {
			_, _ = a.comment("keep-alive"), b.comment("keep-alive")
		} else {
			_, _ = a.writeFrame(f.id, f.event, f.data, nil), b.writeFrame(f.id, f.event, f.data, packed)
		}
		text := bytes.Join(plain.writes, nil)
		want <- len(text)
		go func(w []byte) { _, _ = pw.Write(w) }(bytes.Join(zipped.writes, nil))
		select {
		case b, ok := <-got:
			if !ok || !bytes.Equal(b, text) {
				t.Fatalf("frame %d differs", i)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("frame %d cannot be read before the next one", i)
		}
	}
	close(want)
	_, _ = pw.Write(g.end())
	_ = pw.Close()
	<-got
}

func TestPackedSitePayloadIsSmall(t *testing.T) {
	p := sitePingPayload()
	if n := len(pack(p)); n > len(p)/6 {
		t.Fatalf("%d bytes of %d", n, len(p))
	}
}

func TestJSONAnswersAreCompressed(t *testing.T) {
	long := map[string]string{"k": strings.Repeat("value ", 1000)}
	s := New(Deps{})
	answer := func(path, accept string, h func(w http.ResponseWriter) error) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("Accept-Encoding", accept)
		w := httptest.NewRecorder()
		s.deps.Logger = slog.New(slog.DiscardHandler)
		s.serve(w, r, Route{Method: http.MethodGet, Path: path, Scope: ScopePublic, Handler: func(w http.ResponseWriter, _ *http.Request, _ *requestContext) error { return h(w) }})
		return w
	}
	ok := func(v any) func(http.ResponseWriter) error {
		return func(w http.ResponseWriter) error { writeJSON(w, http.StatusOK, v); return nil }
	}
	w := answer("/api/x", "gzip", ok(long))
	if w.Code != 200 || w.Header().Get("Content-Encoding") != "gzip" || w.Header().Get("Vary") != "Accept-Encoding" || w.Body.Len() > 500 {
		t.Fatalf("%d %v, %d bytes", w.Code, w.Header(), w.Body.Len())
	}
	z, err := gzip.NewReader(w.Body)
	if err != nil {
		t.Fatal(err)
	}
	var back map[string]string
	if err := json.NewDecoder(z).Decode(&back); err != nil || back["k"] != long["k"] {
		t.Fatalf("read back: %v", err)
	}
	for name, w := range map[string]*httptest.ResponseRecorder{
		"not asked for": answer("/api/x", "", ok(long)),
		"short":         answer("/api/x", "gzip", ok(map[string]string{"k": "v"})),
		"sign-in":       answer("/api/auth/login", "gzip", ok(long)),
		"a file": answer("/api/x", "gzip", func(w http.ResponseWriter) error {
			w.Header().Set("Content-Type", "application/octet-stream")
			_, err := w.Write(make([]byte, 5000))
			return err
		}),
	} {
		if w.Code != 200 || w.Header().Get("Content-Encoding") != "" || w.Body.Len() == 0 {
			t.Errorf("%s: %d %v, %d bytes", name, w.Code, w.Header(), w.Body.Len())
		}
	}
	if w := answer("/api/x", "gzip", func(w http.ResponseWriter) error { w.WriteHeader(http.StatusNoContent); return nil }); w.Code != 204 || w.Body.Len() != 0 {
		t.Errorf("no content: %d, %d bytes", w.Code, w.Body.Len())
	}
	if w := answer("/api/x", "gzip", func(http.ResponseWriter) error { panic("x") }); w.Code != 500 || w.Body.Len() == 0 {
		t.Errorf("panic: %d, %d bytes", w.Code, w.Body.Len())
	}
}
