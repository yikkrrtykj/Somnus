package feishubot

import (
	"encoding/binary"
	"errors"
	"strconv"
)

// Frame is the Feishu long-connection frame (pbbp2.Frame of the official
// SDKs), encoded by hand so the bot needs no protobuf dependency:
//
//	1 SeqID uint64, 2 LogID uint64, 3 service int32, 4 method int32,
//	5 headers repeated {1 key string, 2 value string},
//	6 payload_encoding string, 7 payload_type string, 8 payload bytes,
//	9 LogIDNew string
type Frame struct {
	SeqID, LogID    uint64
	Service, Method int32
	Headers         []FrameHeader
	PayloadEncoding string
	PayloadType     string
	Payload         []byte
	LogIDNew        string
}

// FrameHeader is one key/value header of a frame.
type FrameHeader struct{ Key, Value string }

// Frame methods and header names.
const (
	frameControl = 0
	frameData    = 1

	hdrType      = "type"
	hdrMessageID = "message_id"
	hdrSum       = "sum"
	hdrSeq       = "seq"
	hdrBizRt     = "biz_rt"
)

// Header returns the value of key ("" when absent).
func (f *Frame) Header(key string) string {
	for _, h := range f.Headers {
		if h.Key == key {
			return h.Value
		}
	}
	return ""
}

func (f *Frame) headerInt(key string) int {
	n, _ := strconv.Atoi(f.Header(key))
	return n
}

// SetHeader replaces or adds a header.
func (f *Frame) SetHeader(key, value string) {
	for i := range f.Headers {
		if f.Headers[i].Key == key {
			f.Headers[i].Value = value
			return
		}
	}
	f.Headers = append(f.Headers, FrameHeader{key, value})
}

func appendVarint(b []byte, field int, v uint64) []byte {
	b = binary.AppendUvarint(b, uint64(field)<<3)
	return binary.AppendUvarint(b, v)
}

func appendBytes(b []byte, field int, v []byte) []byte {
	b = binary.AppendUvarint(b, uint64(field)<<3|2)
	b = binary.AppendUvarint(b, uint64(len(v)))
	return append(b, v...)
}

// Marshal encodes the frame. The required scalar fields are always
// written, as proto2 requires.
func (f *Frame) Marshal() []byte {
	var b []byte
	b = appendVarint(b, 1, f.SeqID)
	b = appendVarint(b, 2, f.LogID)
	b = appendVarint(b, 3, uint64(int64(f.Service)))
	b = appendVarint(b, 4, uint64(int64(f.Method)))
	for _, h := range f.Headers {
		var hb []byte
		hb = appendBytes(hb, 1, []byte(h.Key))
		hb = appendBytes(hb, 2, []byte(h.Value))
		b = appendBytes(b, 5, hb)
	}
	if f.PayloadEncoding != "" {
		b = appendBytes(b, 6, []byte(f.PayloadEncoding))
	}
	if f.PayloadType != "" {
		b = appendBytes(b, 7, []byte(f.PayloadType))
	}
	if f.Payload != nil {
		b = appendBytes(b, 8, f.Payload)
	}
	if f.LogIDNew != "" {
		b = appendBytes(b, 9, []byte(f.LogIDNew))
	}
	return b
}

var errFrame = errors.New("malformed frame")

// fields walks the protobuf fields of b. Unknown fields are skipped.
func fields(b []byte, fn func(field int, wire int, v uint64, data []byte) error) error {
	for len(b) > 0 {
		key, n := binary.Uvarint(b)
		if n <= 0 {
			return errFrame
		}
		b = b[n:]
		field, wire := int(key>>3), int(key&7)
		switch wire {
		case 0:
			v, n := binary.Uvarint(b)
			if n <= 0 {
				return errFrame
			}
			b = b[n:]
			if err := fn(field, wire, v, nil); err != nil {
				return err
			}
		case 1:
			if len(b) < 8 {
				return errFrame
			}
			b = b[8:]
		case 2:
			l, n := binary.Uvarint(b)
			if n <= 0 || l > uint64(len(b)-n) {
				return errFrame
			}
			data := b[n : n+int(l)]
			b = b[n+int(l):]
			if err := fn(field, wire, 0, data); err != nil {
				return err
			}
		case 5:
			if len(b) < 4 {
				return errFrame
			}
			b = b[4:]
		default:
			return errFrame
		}
	}
	return nil
}

// UnmarshalFrame decodes a frame.
func UnmarshalFrame(b []byte) (*Frame, error) {
	f := &Frame{}
	err := fields(b, func(field, wire int, v uint64, data []byte) error {
		switch {
		case field == 1 && wire == 0:
			f.SeqID = v
		case field == 2 && wire == 0:
			f.LogID = v
		case field == 3 && wire == 0:
			f.Service = int32(v)
		case field == 4 && wire == 0:
			f.Method = int32(v)
		case field == 5 && wire == 2:
			var h FrameHeader
			if err := fields(data, func(field, wire int, _ uint64, d []byte) error {
				if wire == 2 && field == 1 {
					h.Key = string(d)
				} else if wire == 2 && field == 2 {
					h.Value = string(d)
				}
				return nil
			}); err != nil {
				return err
			}
			f.Headers = append(f.Headers, h)
		case field == 6 && wire == 2:
			f.PayloadEncoding = string(data)
		case field == 7 && wire == 2:
			f.PayloadType = string(data)
		case field == 8 && wire == 2:
			f.Payload = append([]byte(nil), data...)
		case field == 9 && wire == 2:
			f.LogIDNew = string(data)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return f, nil
}
