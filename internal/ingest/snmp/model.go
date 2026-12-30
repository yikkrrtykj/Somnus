package snmp

import (
	"context"
	_ "embed" // cisco_products.txt
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The hardware model of a device, from the sources V1 had (its own
// feishu_bridge/device_model.py, then the "hardware" of LibreNMS): the
// chassis of the ENTITY tables, the top-level entities, what the system
// description says and the product that sysObjectID names.

const (
	// lateModel asks this often for this long: a card is written five
	// seconds after the device is in the inventory.
	lateModelEvery = 1500 * time.Millisecond
	lateModelFor   = 6 * time.Second
	modelMaxRows   = 2000
	maxModel       = 64
)

var (
	spaces = regexp.MustCompile(`[\s\x00-\x1f]+`)
	// noModel: V1 GENERIC_DEVICE_MODEL_RE and what clean_device_model drops.
	noModel = regexp.MustCompile(`(?i)^(?:c\d+xx\s+stacking|cisco\s+ios|generic|unknown|n/?a|none|not\s+available|0x[0-9a-f]+|zeroDotZero|\d+)$`)
	// noName: names of the first entity that say nothing of the model.
	noName = regexp.MustCompile(`(?i)stack|switch system|midplane|^(?:chassis|switch)\b`)
)

func cleanModel(s string) string {
	s = strings.TrimSpace(spaces.ReplaceAllString(strings.ToValidUTF8(s, ""), " "))
	if noModel.MatchString(s) {
		return ""
	}
	if r := []rune(s); len(r) > maxModel {
		s = strings.TrimSpace(string(r[:maxModel]))
	}
	return s
}

// entityModel is V1 inventory_device_model: the models of the chassis (all
// different ones of a stack), else those of the top-level entities.
func entityModel(rows []EntityRow) string {
	for _, in := range []func(EntityRow) bool{
		func(e EntityRow) bool { return e.Class == entClassChassis },
		func(e EntityRow) bool { return e.ContainedIn == 0 },
	} {
		var models []string
		for _, e := range rows {
			if m := cleanModel(e.Model); in(e) && m != "" && !slices.Contains(models, m) {
				models = append(models, m)
			}
		}
		if len(models) > 0 {
			return cleanModel(strings.Join(models, " / "))
		}
	}
	return ""
}

// describedModels are the vendors whose sysDescr names the model
// (LibreNMS os_discovery sysDescr_regex), by the start of sysObjectID.
var describedModels = []struct {
	oid string
	re  *regexp.Regexp
}{
	{"1.3.6.1.4.1.28557.", regexp.MustCompile(`(\S+)\s*$`)},                                                   // Hillstone Security Appliance SG-6000-E3965
	{"1.3.6.1.4.1.3097.", regexp.MustCompile(`^\s*(\S+)\s*$`)},                                                // M400
	{"1.3.6.1.4.1.9.6.1.", regexp.MustCompile(`^(CBS\S+|S\S*-\d\S*) \d`)},                                     // CBS350-24P-4G 24-Port Gigabit PoE Managed Switch
	{"1.3.6.1.4.1.2011.", regexp.MustCompile(`\(([^()]+?) V\d{3}R\d{3}`)},                                     // (S5720 V200R011C10SPC600)
	{"1.3.6.1.4.1.25506.", regexp.MustCompile(`(?s)Release .*?[\r\n ](?:HPE FF |HP FF |HPE |HP |H3C )(\S+)`)}, // H3C S5130S-28S-EI
}

func describedModel(sys System) string {
	oid := strings.TrimPrefix(sys.SysObjectID, ".") + "."
	for _, d := range describedModels {
		if strings.HasPrefix(oid, d.oid) {
			if m := d.re.FindStringSubmatch(sys.SysDescr); m != nil {
				return cleanModel(m[1])
			}
		}
	}
	return ""
}

// ciscoProducts are the switches and firewalls of CISCO-PRODUCTS-MIB, one
// "number name" a line; stacks are left out, they name no model.
//
//go:embed cisco_products.txt
var ciscoProducts string

func productModel(sysObjectID string) string {
	n, ok := strings.CutPrefix(strings.TrimPrefix(sysObjectID, "."), "1.3.6.1.4.1.9.1.")
	if _, err := strconv.Atoi(n); !ok || err != nil {
		return ""
	}
	_, rest, ok := strings.Cut("\n"+ciscoProducts, "\n"+n+" ")
	if !ok {
		return ""
	}
	name, _, _ := strings.Cut(rest, "\n")
	return strings.TrimPrefix(name, "cisco")
}

// model is what the run read of it.
func model(r Report) string {
	if m := entityModel(r.Entities); m != "" {
		return m
	}
	if m := describedModel(r.System); m != "" {
		return m
	}
	if m := productModel(r.System.SysObjectID); m != "" {
		return m
	}
	for _, e := range r.Entities {
		if name := cleanModel(e.Name); e.Index == 1 && e.ContainedIn == 0 && !noName.MatchString(name) {
			return name
		}
	}
	return ""
}

// lateModel reads the three ENTITY columns that name the model by
// themselves, when the run r did not have them: the agent has no
// entLastChangeTime, a firewall is not asked for the tables, or a switch
// that just started does not have them yet, so it is asked a few times. It
// asks once per boot of the device and returns "" when there is nothing to
// add.
func lateModel(ctx context.Context, memo *Memo, r Report, read func(context.Context) []EntityRow) string {
	if memo == nil || r.Sections[CapEntity].Status == SectionComplete || entityModel(r.Entities) != "" || describedModel(r.System) != "" {
		return ""
	}
	memo.mu.Lock()
	defer memo.mu.Unlock()
	if memo.modelAsked {
		return ""
	}
	memo.modelAsked = true
	ctx, cancel := context.WithTimeout(ctx, lateModelFor)
	defer cancel()
	for {
		if m := entityModel(read(ctx)); m != "" {
			return m
		}
		select {
		case <-ctx.Done():
			return ""
		case <-time.After(lateModelEvery):
		}
	}
}

func readModel(ctx context.Context, s *Session) (rows []EntityRow) {
	defer s.gentle()()
	t := walkColumns(ctx, s, modelMaxRows, oidEntPhysicalClass, oidEntPhysicalModel, oidEntPhysicalContained)
	for _, idx := range sortedIndexes(t.rows) {
		row := t.rows[idx]
		e := EntityRow{Model: strOf(row[1]), ContainedIn: -1}
		e.Index, _ = singleIndex(idx)
		e.Class, _ = intOf(row[0])
		if in, ok := intOf(row[2]); ok {
			e.ContainedIn = in
		}
		rows = append(rows, e)
	}
	return rows
}
