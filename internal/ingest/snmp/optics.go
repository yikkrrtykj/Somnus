package snmp

import (
	"context"
	"math"
	"strconv"
)

// CapOptics reads transceiver optical power (dBm sensors) for the Feishu
// optical power inspection (V1 LibreNMS dbm sensors). Cisco's
// CISCO-ENTITY-SENSOR-MIB is read first; an agent without it falls back to
// the standard ENTITY-SENSOR-MIB (RFC 3433).
const CapOptics = "optics"

func init() { KnownCapabilities[CapOptics] = true }

var (
	// CISCO-ENTITY-SENSOR-MIB entSensorValueTable, indexed by entPhysicalIndex.
	oidEntSensorType      = mustOID("1.3.6.1.4.1.9.9.91.1.1.1.1.1")
	oidEntSensorScale     = mustOID("1.3.6.1.4.1.9.9.91.1.1.1.1.2")
	oidEntSensorPrecision = mustOID("1.3.6.1.4.1.9.9.91.1.1.1.1.3")
	oidEntSensorValue     = mustOID("1.3.6.1.4.1.9.9.91.1.1.1.1.4")
	oidEntSensorStatus    = mustOID("1.3.6.1.4.1.9.9.91.1.1.1.1.5")
	// ENTITY-SENSOR-MIB entPhySensorTable, indexed by entPhysicalIndex.
	oidEntPhySensorType      = mustOID("1.3.6.1.2.1.99.1.1.1.1")
	oidEntPhySensorScale     = mustOID("1.3.6.1.2.1.99.1.1.1.2")
	oidEntPhySensorPrecision = mustOID("1.3.6.1.2.1.99.1.1.1.3")
	oidEntPhySensorValue     = mustOID("1.3.6.1.2.1.99.1.1.1.4")
	oidEntPhySensorOper      = mustOID("1.3.6.1.2.1.99.1.1.1.5")
)

const (
	sensorTypeDBm = 14 // SensorDataType dBm in both MIBs
	sensorOK      = 1  // ok(1) in both status columns
	// MaxSensorRows bounds one sensor table walk (a large stack has
	// several sensors per transceiver).
	MaxSensorRows = 8192
	nameBatch     = 20
)

// OpticReading is one dBm sensor. OK is false when the agent says the
// sensor is unavailable or failed; its value is then not a reading.
type OpticReading struct {
	EntPhysicalIndex int     `json:"ent_physical_index"`
	Name             string  `json:"name"`
	DBm              float64 `json:"dbm"`
	OK               bool    `json:"ok"`
}

// scaleExp maps SensorDataScale (yocto(1) … yotta(17), units(9)) to a
// power of ten.
func scaleExp(scale int) (int, bool) {
	if scale < 1 || scale > 17 {
		return 0, false
	}
	return (scale - 9) * 3, true
}

func sensorValue(value, scale, precision int) (float64, bool) {
	exp, ok := scaleExp(scale)
	if !ok || precision < -8 || precision > 9 {
		return 0, false
	}
	v := float64(value) * math.Pow10(exp-precision)
	if math.IsNaN(v) || math.IsInf(v, 0) || v < -100 || v > 100 {
		return 0, false
	}
	return math.Round(v*100) / 100, true
}

func (c Collector) optics(ctx context.Context, s *Session, r *Report) {
	t := walkColumns(ctx, s, MaxSensorRows, oidEntSensorType, oidEntSensorScale, oidEntSensorPrecision, oidEntSensorValue, oidEntSensorStatus)
	if t.status == SectionEmpty {
		t = walkColumns(ctx, s, MaxSensorRows, oidEntPhySensorType, oidEntPhySensorScale, oidEntPhySensorPrecision, oidEntPhySensorValue, oidEntPhySensorOper)
	}
	if t.status == SectionEmpty {
		r.Sections[CapOptics] = Section{Status: SectionUnsupported}
		return
	}
	bad := 0
	for _, idx := range sortedIndexes(t.rows) {
		row := t.rows[idx]
		if typ, ok := intOf(row[0]); !ok || typ != sensorTypeDBm {
			continue
		}
		ent, ok := singleIndex(idx)
		scale, oks := intOf(row[1])
		prec, okp := intOf(row[2])
		val, okv := intOf(row[3])
		if !ok || !oks || !okp || !okv {
			bad++
			continue
		}
		st, _ := intOf(row[4])
		dbm, okd := sensorValue(val, scale, prec)
		r.Optics = append(r.Optics, OpticReading{EntPhysicalIndex: ent, DBm: dbm, OK: okd && st == sensorOK})
	}
	c.opticNames(ctx, s, r)
	c.finish(r, CapOptics, t, len(r.Optics), bad)
}

// opticNames names each sensor after its entity (for example
// "Te1/1/1 Receive Power Sensor"). The ENTITY walk of this run is used
// when there was one; otherwise the names are read for these sensors only.
func (c Collector) opticNames(ctx context.Context, s *Session, r *Report) {
	names := map[int]string{}
	for _, e := range r.Entities {
		if e.Name != "" {
			names[e.Index] = e.Name
		} else if e.Descr != "" {
			names[e.Index] = e.Descr
		}
	}
	var missing []int
	for _, o := range r.Optics {
		if names[o.EntPhysicalIndex] == "" {
			missing = append(missing, o.EntPhysicalIndex)
		}
	}
	for start := 0; start < len(missing); start += nameBatch {
		if ctx.Err() != nil || s.budget() != nil {
			break
		}
		end := min(start+nameBatch, len(missing))
		oids := make([]OID, 0, end-start)
		for _, idx := range missing[start:end] {
			oids = append(oids, append(append(OID{}, oidEntPhysicalName...), uint32(idx)))
		}
		vals, err := s.Get(ctx, oids)
		if err != nil {
			break
		}
		for i, idx := range missing[start:end] {
			if v := vals[oids[i].String()]; v.Kind == KindOctets {
				names[idx] = printable(v.Bytes)
			}
		}
	}
	for i := range r.Optics {
		r.Optics[i].Name = names[r.Optics[i].EntPhysicalIndex]
		if r.Optics[i].Name == "" {
			r.Optics[i].Name = "entPhysicalIndex " + strconv.Itoa(r.Optics[i].EntPhysicalIndex)
		}
	}
}
