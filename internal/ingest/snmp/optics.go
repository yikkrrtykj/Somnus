package snmp

import (
	"context"
	"math"
	"strconv"
	"time"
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
	m := &c.Memo.sensors
	// The list follows the ENTITY rows of this run: a module put in or
	// taken out changes those.
	if c.Memo.entity.at.IsZero() || !held(m.at, r.SystemAt, memoHold) {
		if !c.opticSensors(ctx, s, r) {
			return
		}
	}
	valueCol, statusCol := oidEntSensorValue, oidEntSensorStatus
	if m.std {
		valueCol, statusCol = oidEntPhySensorValue, oidEntPhySensorOper
	}
	oids := make([]OID, 0, 2*len(m.list))
	for _, x := range m.list {
		oids = append(oids, instance(valueCol, x.entity), instance(statusCol, x.entity))
	}
	vals, err := s.Get(ctx, oids)
	if err != nil {
		r.Sections[CapOptics] = failedSection(classify(ctx, err), 0)
		return
	}
	bad := m.unread
	for i, x := range m.list {
		val, ok := intOf(vals[oids[2*i].String()])
		if !ok {
			bad++
			m.at = time.Time{} // gone: read the list again next time
			continue
		}
		st, _ := intOf(vals[oids[2*i+1].String()])
		dbm, okd := sensorValue(val, x.scale, x.precision)
		r.Optics = append(r.Optics, OpticReading{EntPhysicalIndex: x.entity, DBm: dbm, OK: okd && st == sensorOK})
	}
	c.opticNames(ctx, s, r)
	finish(r, CapOptics, table{status: SectionComplete, count: len(m.list)}, len(r.Optics), bad)
}

func instance(col OID, index int) OID { return append(append(OID{}, col...), uint32(index)) }

// opticSensors finds the dBm sensors: one column of the sensor table, and
// the scale and precision of those sensors only. A switch has a sensor for
// every temperature, voltage and fan too, and is slow to answer for them.
// On failure it records the section and reports false.
func (c Collector) opticSensors(ctx context.Context, s *Session, r *Report) bool {
	m := &c.Memo.sensors
	m.at, m.std, m.list, m.unread = time.Time{}, false, nil, 0
	defer s.gentle()()
	t := walkColumns(ctx, s, MaxSensorRows, oidEntSensorType)
	scaleCol, precisionCol := oidEntSensorScale, oidEntSensorPrecision
	if t.status == SectionEmpty {
		m.std = true
		t = walkColumns(ctx, s, MaxSensorRows, oidEntPhySensorType)
		scaleCol, precisionCol = oidEntPhySensorScale, oidEntPhySensorPrecision
	}
	switch t.status {
	case SectionComplete:
	case SectionEmpty:
		r.Sections[CapOptics] = Section{Status: SectionUnsupported}
		return false
	default:
		finish(r, CapOptics, t, 0, 0)
		return false
	}
	var oids []OID
	var entities []int
	for _, idx := range sortedIndexes(t.rows) {
		ent, ok := singleIndex(idx)
		if typ, isInt := intOf(t.rows[idx][0]); ok && isInt && typ == sensorTypeDBm {
			entities = append(entities, ent)
			oids = append(oids, instance(scaleCol, ent), instance(precisionCol, ent))
		}
	}
	vals, err := s.Get(ctx, oids)
	if err != nil {
		r.Sections[CapOptics] = failedSection(classify(ctx, err), 0)
		return false
	}
	for i, ent := range entities {
		scale, oks := intOf(vals[oids[2*i].String()])
		precision, okp := intOf(vals[oids[2*i+1].String()])
		if !oks || !okp {
			m.unread++
			continue
		}
		m.list = append(m.list, sensorMeta{ent, scale, precision})
	}
	if m.unread == 0 {
		m.at = r.SystemAt
	}
	return true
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
