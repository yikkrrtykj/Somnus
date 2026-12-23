package wsconfig

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
)

// Stable reasons of configuration errors (language neutral).
const (
	ReasonSecretKeepWithoutValue = "secret_keep_without_value"
	ReasonSecretInvalid          = "secret_input_invalid"
	// ReasonSecretKeepRebound: a secret was kept while where it is sent
	// (kind, address, port, URL or SSH host key) changed.
	// The value must be entered again, so a user who may edit the
	// configuration but never sees secrets cannot redirect one to a host
	// of their choice.
	ReasonSecretKeepRebound = "secret_keep_destination_changed"
	ReasonSchemaInvalid     = "config_schema_invalid"
)

func escapeSeg(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "~", "~0"), "/", "~1")
}

// lookup returns the value at a JSON pointer in t.
func lookup(t any, ptr string) (any, bool) {
	if ptr == "" {
		return t, true
	}
	cur := t
	for _, seg := range strings.Split(ptr[1:], "/") {
		seg = strings.ReplaceAll(strings.ReplaceAll(seg, "~1", "/"), "~0", "~")
		switch x := cur.(type) {
		case map[string]any:
			v, ok := x[seg]
			if !ok {
				return nil, false
			}
			cur = v
		case []any:
			i, err := strconv.Atoi(seg)
			if err != nil || i < 0 || i >= len(x) {
				return nil, false
			}
			cur = x[i]
		default:
			return nil, false
		}
	}
	return cur, true
}

// mapSecrets replaces every secret object in t (in place) with fn(path,
// inner) and returns the first error.
func mapSecrets(t any, path string, fn func(path string, inner json.RawMessage) (any, error)) (any, error) {
	if inner, ok := secretObject(t); ok {
		return fn(path, inner)
	}
	switch x := t.(type) {
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			v, err := mapSecrets(x[k], path+"/"+escapeSeg(k), fn)
			if err != nil {
				return nil, err
			}
			if v == nil {
				delete(x, k)
			} else {
				x[k] = v
			}
		}
	case []any:
		for i := range x {
			v, err := mapSecrets(x[i], path+"/"+strconv.Itoa(i), fn)
			if err != nil {
				return nil, err
			}
			x[i] = v
		}
	}
	return t, nil
}

func secretWrap(v any) map[string]any { return map[string]any{SecretKey: v} }

// Redact returns a copy of a whose secrets show only whether they are set.
// It is the only form any API response or audit record carries.
func Redact(a Aggregate) (Aggregate, error) {
	t, err := tree(a)
	if err != nil {
		return Aggregate{}, err
	}
	out, err := mapSecrets(t, "", func(_ string, inner json.RawMessage) (any, error) {
		var s Sealed
		set := json.Unmarshal(inner, &s) == nil && s.Data != ""
		return secretWrap(Redacted{Set: set}), nil
	})
	if err != nil {
		return Aggregate{}, err
	}
	return fromTree(out.(map[string]any))
}

// ResolveSecrets turns a client's candidate (secret inputs: keep / value /
// clear, or the redacted {"set": ...} echoed back meaning keep) into a
// stored aggregate: kept secrets are copied from prior at the same path
// (a placeholder never overwrites a value), new values are sealed, cleared
// ones removed. A client can never inject sealed ciphertext.
func ResolveSecrets(candidate Aggregate, prior Aggregate, ws string, s Sealer) (Aggregate, error) {
	t, err := tree(candidate)
	if err != nil {
		return Aggregate{}, err
	}
	pt, err := tree(prior)
	if err != nil {
		return Aggregate{}, err
	}
	out, err := mapSecrets(t, "", func(path string, inner json.RawMessage) (any, error) {
		var probe map[string]json.RawMessage
		if err := json.Unmarshal(inner, &probe); err != nil {
			return nil, apperr.Reasoned(apperr.CodeBadRequest, ReasonSecretInvalid, "secret input must be an object", map[string]any{"path": path})
		}
		for k := range probe {
			switch k {
			case "keep", "value", "clear", "set":
			default:
				return nil, apperr.Reasoned(apperr.CodeBadRequest, ReasonSecretInvalid, "secret input accepts keep, value or clear", map[string]any{"path": path})
			}
		}
		var in SecretInput
		_ = json.Unmarshal(inner, &in)
		_, echoed := probe["set"]
		switch {
		case in.Value != nil && (in.Keep || in.Clear):
			return nil, apperr.Reasoned(apperr.CodeBadRequest, ReasonSecretInvalid, "secret input must set exactly one of keep, value or clear", map[string]any{"path": path})
		case in.Value != nil:
			if *in.Value == "" || len(*in.Value) > 4096 {
				return nil, apperr.Reasoned(apperr.CodeBadRequest, ReasonSecretInvalid, "secret value must be 1-4096 bytes", map[string]any{"path": path})
			}
			if v, ok := secretValidators[path]; ok {
				if err := v(*in.Value); err != nil {
					return nil, apperr.Reasoned(apperr.CodeBadRequest, ReasonSecretInvalid, "secret value is not valid for this field", map[string]any{"path": path, "code": err.Error()})
				}
			}
			sealed, err := seal(s, ws, path, *in.Value)
			if err != nil {
				return nil, err
			}
			return secretWrap(sealed), nil
		case in.Clear:
			return nil, nil
		case in.Keep || echoed:
			if field := destinationChanged(t, pt, path); field != "" {
				return nil, apperr.Reasoned(apperr.CodeConflict, ReasonSecretKeepRebound, "the secret's destination changed; enter the secret again", map[string]any{"path": path, "field": field})
			}
			prev, ok := lookup(pt, path)
			if inner, isSecret := secretObject(prev); ok && isSecret {
				var sealed Sealed
				if json.Unmarshal(inner, &sealed) == nil && sealed.Data != "" {
					return secretWrap(sealed), nil
				}
			}
			if echoed {
				var r Redacted
				if json.Unmarshal(inner, &r) == nil && !r.Set {
					return nil, nil
				}
			}
			return nil, apperr.Reasoned(apperr.CodeConflict, ReasonSecretKeepWithoutValue, "a kept secret has no current value", map[string]any{"path": path})
		}
		return nil, apperr.Reasoned(apperr.CodeBadRequest, ReasonSecretInvalid, "secret input must set keep, value or clear", map[string]any{"path": path})
	})
	if err != nil {
		return Aggregate{}, err
	}
	return fromTree(out.(map[string]any))
}

// destinationKeys are the sibling fields that say where a secret is sent.
var destinationKeys = []string{"kind", "address", "port", "url", "ssh_host_key", "app_id", "lark"}

// destinationChanged names the sibling field that says where the secret at
// path is sent and differs from prior while the secret is kept, or "". A
// secret with no prior value is left to the usual keep check. (The Feishu
// sign secret only signs and is never sent, so it has no destination here.)
//
// Writing down the SSH host key for the first time sends the password
// nowhere new: the device is the same one, and only now is it held to a key.
// Replacing or clearing a key is a change. So is another port, but not the
// usual one written out.
func destinationChanged(cand, prior any, path string) string {
	parent := path[:strings.LastIndex(path, "/")]
	pp, ok := lookup(prior, parent)
	if !ok {
		return ""
	}
	pm, _ := pp.(map[string]any)
	cp, _ := lookup(cand, parent)
	cm, _ := cp.(map[string]any)
	if pm == nil {
		return ""
	}
	for _, k := range destinationKeys {
		a, _ := json.Marshal(destinationValue(cm, k))
		b, _ := json.Marshal(destinationValue(pm, k))
		if bytes.Equal(a, b) || k == "ssh_host_key" && destinationValue(pm, k) == "" {
			continue
		}
		return k
	}
	return ""
}

// destinationValue is the field k as it takes effect.
func destinationValue(m map[string]any, k string) any {
	v := m[k]
	switch k {
	case "port":
		if n := fmt.Sprint(v); v == nil || n == "0" {
			switch m["kind"] {
			case "cisco_ssh":
				return "22"
			case "cisco_telnet":
				return "23"
			}
			return ""
		} else {
			return n
		}
	case "url":
		s, _ := v.(string)
		return strings.TrimRight(strings.TrimSpace(s), "/")
	case "address", "ssh_host_key", "kind", "app_id":
		s, _ := v.(string)
		return strings.TrimSpace(s)
	case "lark":
		on, _ := v.(bool)
		return on
	}
	return v
}
