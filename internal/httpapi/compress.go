package httpapi

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"encoding/binary"
	"hash/crc32"
	"net/http"
	"strings"
	"sync"
)

// The live data of a large site is a megabyte a second or so for a page that
// is open far away, over a VPN or a phone. It shrinks to about a tenth.

// ---- Event streams -----------------------------------------------------------

// gzipStream is one event stream as gzip. Its frames are made of blocks that
// stand on their own, so an event is compressed once for everybody who reads
// it, not by every connection, and a connection keeps no compressor.
type gzipStream struct {
	sum  uint32
	size uint32
}

var gzipHeader = []byte{0x1f, 0x8b, 8, 0, 0, 0, 0, 0, 0, 255}

var packers = sync.Pool{New: func() any {
	w, _ := flate.NewWriter(nil, flate.DefaultCompression)
	return w
}}

// pack returns b as deflate blocks that end on a byte and refer to nothing
// before them.
func pack(b []byte) []byte {
	var out bytes.Buffer
	out.Grow(len(b)/8 + 64)
	w := packers.Get().(*flate.Writer)
	w.Reset(&out)
	_, _ = w.Write(b) // a Buffer takes everything
	_ = w.Flush()
	packers.Put(w)
	return out.Bytes()
}

// stored appends b to dst as deflate blocks that are not compressed. final
// marks the last one of the stream.
func stored(dst, b []byte, final bool) []byte {
	for {
		n := min(len(b), 0xffff)
		last := byte(0)
		if final && n == len(b) {
			last = 1
		}
		dst = append(dst, last)
		dst = binary.LittleEndian.AppendUint16(dst, uint16(n))
		dst = binary.LittleEndian.AppendUint16(dst, ^uint16(n))
		dst = append(dst, b[:n]...)
		if b = b[n:]; len(b) == 0 {
			return dst
		}
	}
}

func (g *gzipStream) count(b []byte) {
	g.sum = crc32.Update(g.sum, crc32.IEEETable, b)
	g.size += uint32(len(b))
}

// frame appends head, body and tail to dst; packed is pack(body). An empty
// block ends it: a reader hands on what it has when it meets one.
func (g *gzipStream) frame(dst, head, body, packed, tail []byte) []byte {
	g.count(head)
	g.count(body)
	g.count(tail)
	dst = stored(dst, head, false)
	if len(body) > 0 {
		dst = append(dst, packed...)
	}
	return stored(stored(dst, tail, false), nil, false)
}

// end is what closes the stream.
func (g *gzipStream) end() []byte {
	b := stored(nil, nil, true)
	b = binary.LittleEndian.AppendUint32(b, g.sum)
	return binary.LittleEndian.AppendUint32(b, g.size)
}

// ---- JSON answers --------------------------------------------------------------

// zipLeast is the size from which compressing an answer pays.
const zipLeast = 1024

var zippers = sync.Pool{New: func() any {
	w, _ := gzip.NewWriterLevel(nil, gzip.BestSpeed)
	return w
}}

// zipAnswer compresses a JSON answer. Whether it does is decided at the first
// write, which for writeJSON is the whole answer.
type zipAnswer struct {
	http.ResponseWriter
	status int
	sent   bool
	z      *gzip.Writer
}

func (w *zipAnswer) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *zipAnswer) WriteHeader(status int) {
	if !w.sent && w.status == 0 {
		w.status = status
	}
}

func (w *zipAnswer) send(zip bool) {
	w.sent = true
	if zip {
		w.Header().Set("Content-Encoding", "gzip")
		w.z = zippers.Get().(*gzip.Writer)
		w.z.Reset(w.ResponseWriter)
	}
	if w.status != 0 {
		w.ResponseWriter.WriteHeader(w.status)
	}
}

func (w *zipAnswer) Write(b []byte) (int, error) {
	if !w.sent {
		h := w.Header()
		json := strings.HasPrefix(h.Get("Content-Type"), "application/json")
		if json {
			h.Add("Vary", "Accept-Encoding")
		}
		w.send(json && len(b) >= zipLeast && h.Get("Content-Encoding") == "" && h.Get("Content-Length") == "")
	}
	if w.z != nil {
		return w.z.Write(b)
	}
	return w.ResponseWriter.Write(b)
}

// finish sends what is left.
func (w *zipAnswer) finish() {
	if !w.sent {
		w.send(false)
	}
	if w.z != nil {
		_ = w.z.Close()
		w.z.Reset(nil)
		zippers.Put(w.z)
		w.z = nil
	}
}
