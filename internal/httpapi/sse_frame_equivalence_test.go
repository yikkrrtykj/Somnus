package httpapi

import (
	"bytes"
	"io"
	"math/rand/v2"
	"net/http"
	"strings"
	"testing"
	"time"
)

// writeRecorder records every Write call separately (a frame must reach
// the connection in the same writes as before).
type writeRecorder struct {
	h      http.Header
	writes [][]byte
}

func (w *writeRecorder) Header() http.Header { return w.h }
func (w *writeRecorder) Write(b []byte) (int, error) {
	w.writes = append(w.writes, bytes.Clone(b))
	return len(b), nil
}
func (w *writeRecorder) WriteString(s string) (int, error) { return w.Write([]byte(s)) }
func (w *writeRecorder) WriteHeader(int)                   {}
func (w *writeRecorder) Flush()                            {}

// writeFrameReference is writeFrame as it was before the pooled buffer.
func writeFrameReference(sw sseWriter, id, event string, b []byte) error {
	_ = sw.rc.SetWriteDeadline(time.Now().Add(sw.max))
	msg := ""
	if id != "" {
		msg += "id: " + id + "\n"
	}
	if event != "" {
		msg += "event: " + event + "\n"
	}
	if b != nil {
		msg += "data: " + string(b) + "\n"
	}
	if _, err := io.WriteString(sw.w, msg+"\n"); err != nil {
		return err
	}
	return sw.rc.Flush()
}

func TestWriteFrameMatchesReference(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 8))
	pick := func(opts ...string) string { return opts[r.IntN(len(opts))] }
	for i := range 5000 {
		id := pick("", "abcdef012345-1a2b3c4d-1-42", "x")
		event := pick("", "domain", "snapshot", "resync", "revoked")
		var data []byte
		switch r.IntN(4) {
		case 0: // nil: no data line
		case 1:
			data = []byte{}
		case 2:
			data = []byte(`{"reason":"queue_overflow"}`)
		default:
			data = []byte(strings.Repeat(`{"k":"v\u00e9"},`, r.IntN(1<<r.IntN(16))))
		}
		got, want := &writeRecorder{h: http.Header{}}, &writeRecorder{h: http.Header{}}
		if err := (sseWriter{w: got, rc: http.NewResponseController(got), max: time.Second}).writeFrame(id, event, data, nil); err != nil {
			t.Fatal(err)
		}
		if err := writeFrameReference(sseWriter{w: want, rc: http.NewResponseController(want), max: time.Second}, id, event, data); err != nil {
			t.Fatal(err)
		}
		if len(got.writes) != len(want.writes) {
			t.Fatalf("case %d: %d writes, want %d", i, len(got.writes), len(want.writes))
		}
		for j := range got.writes {
			if !bytes.Equal(got.writes[j], want.writes[j]) {
				t.Fatalf("case %d write %d: %q, want %q", i, j, got.writes[j], want.writes[j])
			}
		}
	}
}
