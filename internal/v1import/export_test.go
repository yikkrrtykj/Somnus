package v1import

import (
	"encoding/json"
	"fmt"
)

// Number renders an imported numeric value exactly (tests, reports).
func Number(v any) string {
	switch t := v.(type) {
	case json.Number:
		return t.String()
	case nil:
		return ""
	default:
		return fmt.Sprint(t)
	}
}
