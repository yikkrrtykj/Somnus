// Package logging builds the structured logger with secret redaction.
package logging

import (
	"io"
	"log/slog"
	"strings"
)

// Redacted replaces sensitive attribute values.
const Redacted = "[REDACTED]"

var sensitiveFragments = []string{
	"password", "passwd", "secret", "token", "community", "authorization",
	"cookie", "session", "credential", "apikey", "api_key", "private_key", "hmac",
	"pwd", "passphrase", "psk",
}

// IsSensitiveKey reports whether a log attribute key must never carry a value.
func IsSensitiveKey(key string) bool {
	lower := strings.ToLower(key)
	// "pass" alone is too common a fragment (passive, bypass), so only a
	// whole "pass" word counts: pass, ftp_pass, pass_hash.
	if lower == "pass" || strings.HasSuffix(lower, "_pass") || strings.HasPrefix(lower, "pass_") {
		return true
	}
	for _, fragment := range sensitiveFragments {
		if strings.Contains(lower, fragment) {
			return true
		}
	}
	return false
}

// New returns a JSON logger writing to w. Sensitive keys are redacted at every
// nesting level, including attributes inside groups.
func New(w io.Writer, level slog.Level) *slog.Logger {
	return slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{
		Level: level,
		ReplaceAttr: func(groups []string, attr slog.Attr) slog.Attr {
			if IsSensitiveKey(attr.Key) {
				return slog.String(attr.Key, Redacted)
			}
			return attr
		},
	}))
}

// ParseLevel converts a configured level name.
func ParseLevel(name string) (slog.Level, bool) {
	switch strings.ToLower(name) {
	case "", "info":
		return slog.LevelInfo, true
	case "debug":
		return slog.LevelDebug, true
	case "warn", "warning":
		return slog.LevelWarn, true
	case "error":
		return slog.LevelError, true
	}
	return slog.LevelInfo, false
}
