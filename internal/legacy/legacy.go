// Package legacy holds the names that the data of an installation still has
// when it began before 2.3.2: 2.3.2 renamed the program, its folders and
// files, and reads what is stored under the old names. So does this release,
// and nothing more: it installs over 2.3.2 or later only (deploy/lib.sh).
package legacy

import (
	"bytes"
	"encoding/json"
	"strings"
)

// RestoredMark is the application_id of a database that a release up to 2.3.1
// restored from a backup ("MV2R").
const RestoredMark = 0x4d563252

// SecretPurpose is what the key of the configuration secrets was derived for.
const SecretPurpose = "monitor-v2 config secret"

// Tables that kept what was imported from the program before Somnus 2.
// Migration 32 drops them; one that has rows stays as it is.
var Tables = []string{"v1_incidents", "import_runs"}

// Recorded are the metrics that the recording rules of a release up to 2.3.1
// wrote, by the name of today: the history of before the upgrade.
var Recorded = map[string]string{
	"somnus:interface_in_bits:rate5m":  "monitor_v2:interface_in_bits:rate5m",
	"somnus:interface_out_bits:rate5m": "monitor_v2:interface_out_bits:rate5m",
}

// credentials are the names the pages gave the SNMP credentials of a
// configuration, and what they are called now.
var credentials = map[string]string{"v1-snmp": "snmp", "v1-snmp-firewall": "snmp-firewall"}

// CommunityEnv is the variable a configuration without a community pointed to,
// CommunityEnvNow what it is called now.
const (
	CommunityEnv    = "MONITOR_V1_SNMP_COMMUNITY"
	CommunityEnvNow = "SOMNUS_SNMP_COMMUNITY"
)

// The counters of the dense pings and the job that scrapes them, up to 2.3.1:
// the loss of before the upgrade.
const (
	PingSeconds     = "monitor_ping_seconds_total"
	PingLostSeconds = "monitor_ping_lost_seconds_total"
	PingJob         = "monitor-ping"
)

// ConfigDir is where the files a configuration names were, ConfigDirNow where
// 2.3.2 took them.
const (
	ConfigDir    = "/etc/monitor-v2/"
	ConfigDirNow = "/etc/somnus/"
)

// sources say where a configuration, or a part of it, came from.
var sources = map[string]string{"v2-default": "default", "v1-import": "import", "v1_default": "default", "v1_port_speed": "port_speed"}

// Source is what a stored source is called now.
func Source(stored string) string {
	if now, ok := sources[stored]; ok {
		return now
	}
	return stored
}

// Config gives the names in a stored, exported or posted configuration that
// are of today. The secrets in it stay as they are, sealed under the path they
// had (SecretPaths).
func Config(body []byte) []byte {
	if !bytes.Contains(body, []byte(`"v1-snmp`)) && !bytes.Contains(body, []byte(CommunityEnv)) && !bytes.Contains(body, []byte(ConfigDir)) && !holdsSource(body) {
		return body
	}
	var top map[string]any
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if dec.Decode(&top) != nil || dec.More() {
		return body // the strict decode reports it
	}
	object := func(v any) map[string]any { m, _ := v.(map[string]any); return m }
	rename := func(m map[string]any, field string, names map[string]string) {
		if s, ok := m[field].(string); ok && names[s] != "" {
			m[field] = names[s]
		}
	}
	if lines, ok := object(object(top["infra"])["isp"])["capacity"].([]any); ok {
		for _, l := range lines {
			rename(object(l), "source", sources)
		}
	}
	collection := object(top["collection"])
	names := map[string]string{}
	held := object(collection["credentials"])
	for old, now := range credentials {
		// A name the operator chose is not taken from another credential.
		if _, taken := held[now]; taken {
			continue
		}
		names[old] = now
		if c, ok := held[old]; ok {
			held[now] = c
			delete(held, old)
		}
	}
	for _, c := range held {
		c := object(c)
		rename(c, "community_env", map[string]string{CommunityEnv: CommunityEnvNow})
		if file, ok := c["community_file"].(string); ok && strings.HasPrefix(file, ConfigDir) {
			c["community_file"] = ConfigDirNow + strings.TrimPrefix(file, ConfigDir)
		}
	}
	if targets, ok := collection["targets"].([]any); ok {
		for _, t := range targets {
			rename(object(t), "credential", names)
		}
	}
	rename(object(collection["discovery"]), "credential", names)
	out, err := json.Marshal(top)
	if err != nil {
		return body
	}
	return out
}

func holdsSource(body []byte) bool {
	for old := range sources {
		if bytes.Contains(body, []byte(`"`+old+`"`)) {
			return true
		}
	}
	return false
}

// SecretPaths are the paths the secret now at path may have been sealed under:
// its own, and the one with the older name of its credential.
func SecretPaths(path string) []string {
	const in = "/collection/credentials/"
	out := []string{path}
	if rest, ok := strings.CutPrefix(path, in); ok {
		name, field, _ := strings.Cut(rest, "/")
		for old, now := range credentials {
			if name == now {
				out = append(out, in+old+"/"+field)
			}
		}
	}
	return out
}
