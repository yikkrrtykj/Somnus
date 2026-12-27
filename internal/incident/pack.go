package incident

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Sample is one stored probe of a target: nothing is interpolated.
type Sample struct {
	Target, Address, At string
	Valid, OK           bool
	RTTms, Loss         *float64
}

// Packed is what goes into an evidence package.
type Packed struct {
	Timeline Timeline
	Samples  []Sample
	// SamplesNote tells which part of the period the samples cover.
	SamplesNote string
	// Every is how often each kind of data is read, in seconds.
	Every map[string]int
	Built string
}

type manifest struct {
	Version     int               `json:"version"`
	Start       string            `json:"start"`
	End         string            `json:"end"`
	Built       string            `json:"built"`
	Entries     int               `json:"entries"`
	Total       int               `json:"total"`
	Samples     int               `json:"samples"`
	SamplesNote string            `json:"samples_note"`
	EveryS      map[string]int    `json:"every_s"`
	Gaps        []Gap             `json:"gaps"`
	GapsKnown   bool              `json:"gaps_known"`
	Missing     []string          `json:"missing"`
	SHA256      map[string]string `json:"sha256"`
}

// cell keeps a spreadsheet from running a name as a formula.
func cell(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

func sheet(rows [][]string) ([]byte, error) {
	var b bytes.Buffer
	b.WriteString("\ufeff") // Excel then reads it as UTF-8
	w := csv.NewWriter(&b)
	if err := w.WriteAll(rows); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// Zip is the evidence package: the timeline as JSON and as a table, the stored
// probes around each fault, and a manifest with the checksum of each file.
func (p Packed) Zip() ([]byte, error) {
	full, err := json.MarshalIndent(p.Timeline, "", " ")
	if err != nil {
		return nil, err
	}
	lines := [][]string{{"at", "until", "at_kind", "precision_s", "kind", "source", "subject", "port", "category", "from", "to", "text", "device_id", "port_id", "alert", "fault"}}
	for _, x := range p.Timeline.Entries {
		lines = append(lines, []string{x.At, x.Until, x.AtKind, strconv.Itoa(x.PrecisionS), x.Kind, x.Source, cell(x.Subject), cell(x.Port), x.Category, cell(x.From), cell(x.To), cell(x.Text), x.DeviceID, x.PortID, x.Ref, x.Fault})
	}
	table, err := sheet(lines)
	if err != nil {
		return nil, err
	}
	num := func(v *float64) string {
		if v == nil {
			return ""
		}
		return strconv.FormatFloat(*v, 'f', -1, 64)
	}
	probes := [][]string{{"target", "address", "at", "state", "rtt_ms", "loss"}}
	for _, s := range p.Samples {
		state := "no_sample"
		if s.Valid {
			state = map[bool]string{true: "answered", false: "lost"}[s.OK]
		}
		probes = append(probes, []string{cell(s.Target), s.Address, s.At, state, num(s.RTTms), num(s.Loss)})
	}
	samples, err := sheet(probes)
	if err != nil {
		return nil, err
	}
	files := []struct {
		name string
		body []byte
	}{{"timeline.json", full}, {"timeline.csv", table}, {"probes.csv", samples}}
	m := manifest{Version: Version, Start: p.Timeline.Start, End: p.Timeline.End, Built: p.Built, Entries: len(p.Timeline.Entries), Total: p.Timeline.Total,
		Samples: len(p.Samples), SamplesNote: p.SamplesNote, EveryS: p.Every, Gaps: p.Timeline.Gaps, GapsKnown: p.Timeline.GapsKnown, Missing: p.Timeline.Missing, SHA256: map[string]string{}}
	for _, f := range files {
		sum := sha256.Sum256(f.body)
		m.SHA256[f.name] = hex.EncodeToString(sum[:])
	}
	head, err := json.MarshalIndent(m, "", " ")
	if err != nil {
		return nil, err
	}
	files = append(files, struct {
		name string
		body []byte
	}{"manifest.json", head})
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	for _, f := range files {
		w, err := z.CreateHeader(&zip.FileHeader{Name: f.name, Method: zip.Deflate, Modified: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)})
		if err != nil {
			return nil, err
		}
		if _, err := w.Write(f.body); err != nil {
			return nil, fmt.Errorf("%s: %w", f.name, err)
		}
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
