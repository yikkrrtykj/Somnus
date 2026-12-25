package workspace

// purgeKeeps are the tables a deleted Workspace stays in, and why. Its ID is
// never used again, so none of it reaches another event.
var purgeKeeps = map[string]string{
	"workspace_lifecycle":        "the ID stays taken",
	"workspace_lifecycle_events": "who deleted it, and when",
	"workspace_state":            "revision counter",
	"audit_log":                  "append-only",
	"identity_decisions":         "append-only, with the reviews they decided",
	"workspace_archives":         "archives are files an Admin made by hand",
}
