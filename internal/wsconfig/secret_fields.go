package wsconfig

import (
	"bytes"
	"encoding/json"
	"sort"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/collect"
)

// ReasonSecretPlaintext: a credential field holds a bare value instead of a
// secret input (VB-11). Such a value would be stored, diffed and logged in
// clear, so it is refused before anything is written.
const ReasonSecretPlaintext = "secret_plaintext"

// ReasonCommunityMissing: switches are configured, their SNMP community is not.
const ReasonCommunityMissing = "snmp_community_missing"

// SecretFieldPaths are the aggregate's credential fields. Each accepts only
// a secret object ({"$secret": ...}: keep / value / clear input, the
// redacted {"set": ...} echo, or the sealed form at rest) or nothing.
func SecretFieldPaths(a Aggregate) map[string]json.RawMessage {
	out := map[string]json.RawMessage{
		"/integrations/librenms/token":      a.Integrations.LibreNMS.Token,
		"/integrations/librenms/password":   a.Integrations.LibreNMS.Password,
		"/integrations/unpoller/token":      a.Integrations.Unpoller.Token,
		"/integrations/unpoller/password":   a.Integrations.Unpoller.Password,
		PathFeishuWebhook:                   a.Notifications.Feishu.Webhook,
		"/notifications/feishu/sign_secret": a.Notifications.Feishu.SignSecret,
		"/diagnostics/dhcp/password":        a.Diagnostics.DHCP.Password,
		"/diagnostics/dhcp/enable_password": a.Diagnostics.DHCP.EnablePassword,
	}
	if b := a.Notifications.FeishuBot; b != nil {
		out[PathFeishuBotSecret] = b.AppSecret
	}
	// A section that does not decode is reported by its own check.
	var coll struct {
		Credentials map[string]struct {
			Community json.RawMessage `json:"community"`
		} `json:"credentials"`
	}
	if json.Unmarshal(a.Collection, &coll) == nil {
		for name, c := range coll.Credentials {
			out[collect.CommunityPath(name)] = c.Community
		}
	}
	return out
}

// PlaintextSecretPaths lists the credential fields of a that hold anything
// other than a secret object (sorted). The values themselves are never
// returned or logged.
func PlaintextSecretPaths(a Aggregate) []string {
	var out []string
	for path, raw := range SecretFieldPaths(a) {
		t := bytes.TrimSpace(raw)
		if len(t) == 0 || bytes.Equal(t, []byte("null")) {
			continue
		}
		var v any
		if err := json.Unmarshal(t, &v); err != nil {
			out = append(out, path)
			continue
		}
		if _, ok := secretObject(v); !ok {
			out = append(out, path)
		}
	}
	sort.Strings(out)
	return out
}

// RequireSecretInputs refuses a candidate whose credential fields hold a
// bare value. The error names the paths only.
func RequireSecretInputs(a Aggregate) error {
	if p := PlaintextSecretPaths(a); len(p) > 0 {
		return apperr.Reasoned(apperr.CodeBadRequest, ReasonSecretPlaintext,
			"credential fields accept only secret input ({\"$secret\": {\"value\": ...}})", map[string]any{"paths": p})
	}
	return nil
}
