package infra

import (
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/filesd"
)

// Helpers only the tests use.

// Reconcile builds the current lines from the configuration and the
// per-target discovery state. Identity is frozen on metric_target +
// metric_ifindex and the stable port behind it: when the same key comes
// to mean another port (module swap, ifIndex reuse) or another device
// (replacement), the old generation ends and a new one starts at now —
// its history is never stitched to the old one. Names never decide
// identity.
func Reconcile(cfg Config, inv Inventory, now time.Time) Inventory {
	return ReconcileWith(cfg, inv, nil, now)
}

// FilePath returns the controlled file_sd JSON path for (job, workspace).
func (d SNMPTargetDir) FilePath(job, ws string) string { return d.d.File(filesd.JobFile(job, ws)) }
