package httpapi_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/snapshot"
)

// Every JSON field the server can put in a Snapshot is in the OpenAPI
// Snapshot schema. The schema forbids additional properties, so a field
// added in Go but not in the spec (team_names was one) made a valid
// response fail the contract.
func TestSnapshotSchemaListsEveryField(t *testing.T) {
	props, _ := loadSpec(t).Components.Schemas["Snapshot"]["properties"].(map[string]any)
	if len(props) == 0 {
		t.Fatal("Snapshot schema has no properties")
	}
	var walk func(rt reflect.Type)
	walk = func(rt reflect.Type) {
		for i := 0; i < rt.NumField(); i++ {
			f := rt.Field(i)
			if f.Anonymous {
				walk(f.Type)
				continue
			}
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if !f.IsExported() || name == "" || name == "-" {
				continue
			}
			if _, ok := props[name]; !ok {
				t.Errorf("Snapshot field %q (%s) is not in the OpenAPI Snapshot schema", name, f.Name)
			}
		}
	}
	walk(reflect.TypeOf(snapshot.Snapshot{}))
}
