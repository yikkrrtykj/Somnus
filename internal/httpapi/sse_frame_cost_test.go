package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// discardResponse is a ResponseWriter that drops what is written (one
// subscriber's connection, without the network).
type discardResponse struct{ h http.Header }

func (d *discardResponse) Header() http.Header         { return d.h }
func (d *discardResponse) Write(b []byte) (int, error) { return len(b), nil }
func (d *discardResponse) WriteHeader(int)             {}
func (d *discardResponse) Flush()                      {}

// sitePingPayload is a domain event of site size (about 2500 Ping results).
func sitePingPayload() []byte {
	var b strings.Builder
	b.WriteString(`{"domain":"ping","seq":42,"state":{"available":true,"version":9,"config_generation":3,"expired":false,"body":{"targets":[`)
	for i := range 2500 {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"key":"t%05d","group":"infra","name":"SW-%03d","address":"10.%d.%d.%d","state":"up","rtt_ms":1.25,"loss":0,"coverage":1,"valid_samples":30,"sample_at":"2026-12-17T12:00:00.123Z","source":"prometheus"}`, i, i%300, i/65536, (i/256)%256, i%256)
	}
	b.WriteString(`]}}}`)
	return []byte(b.String())
}

// One live domain event written to one subscriber.
func BenchmarkSSEWriteFrameSitePing(b *testing.B) {
	payload := sitePingPayload()
	w := &discardResponse{h: http.Header{}}
	sw := sseWriter{w: w, rc: http.NewResponseController(w), max: 10 * time.Second, maxBytes: 4 << 20}
	b.SetBytes(int64(len(payload)))
	b.ReportAllocs()
	for b.Loop() {
		if _, err := sw.sendPreencoded("abcdef012345-1a2b3c4d-1-12345", "domain", payload, nil); err != nil {
			b.Fatal(err)
		}
	}
}

// A heartbeat-sized frame (the most frequent frame of an idle stream).
func BenchmarkSSEWriteFrameSmall(b *testing.B) {
	w := &discardResponse{h: http.Header{}}
	sw := sseWriter{w: w, rc: http.NewResponseController(w), max: 10 * time.Second}
	b.ReportAllocs()
	for b.Loop() {
		if err := sw.send("", "resync", map[string]string{"reason": "queue_overflow"}); err != nil {
			b.Fatal(err)
		}
	}
}

// A published view served to a polling reader.
func BenchmarkWriteViewSitePing(b *testing.B) {
	var ev struct {
		State struct {
			Body json.RawMessage `json:"body"`
		} `json:"state"`
	}
	if err := json.Unmarshal(sitePingPayload(), &ev); err != nil {
		b.Fatal(err)
	}
	body := ev.State.Body
	w := &discardResponse{h: http.Header{}}
	b.SetBytes(int64(len(body)))
	b.ReportAllocs()
	for b.Loop() {
		writeView(w, body, false)
	}
}
