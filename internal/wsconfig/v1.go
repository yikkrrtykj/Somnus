package wsconfig

import (
	"slices"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/v1import"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/workspace"
)

// moduleOf copies m, so the aggregate does not share the plan's mappings.
func moduleOf(m workspace.Module) Module {
	m.Mappings = slices.Clone(m.Mappings)
	return m
}

// FromV1 is the Schema 2 aggregate of a V1 import plan (C-R04): base (the
// candidate's revision 1: basics, big screen, Remote OB / Business VLAN
// switches) completed with the converted collection, infra and monitor
// sections and the integrations V1 configured. Secrets are never part of
// it (V1 credentials are reported sensitive_not_imported); it is saved as
// an import draft and runs only after its pre-flight passes and an Admin
// applies it.
func FromV1(base Aggregate, plan v1import.Plan) Aggregate {
	a := base
	a.SchemaVersion = SchemaVersion
	a.Basics.EventName = plan.Settings.EventName
	a.Bigscreen.Layout = plan.Settings.StageLayout
	a.Bigscreen.StageGroups = plan.Settings.StageGroups
	if a.Bigscreen.StageGroups == nil {
		a.Bigscreen.StageGroups = [][]int{}
	}
	if a.Bigscreen.Language == "" {
		a.Bigscreen.Language = "zh-CN"
	}
	a.RemoteOB, a.BusinessVLAN = normalizeModule(moduleOf(plan.Settings.RemoteOB)), normalizeModule(moduleOf(plan.Settings.BusinessVLAN))
	c := plan.Conversion
	a.Collection, a.Infra, a.Monitor = c.Collection, c.Infra, c.Monitor
	if u := c.UniFi; u.URL != "" {
		// Off until the password is entered again.
		a.Integrations.UniFi = UniFi{URL: u.URL, Sites: u.Sites, VerifyTLS: u.VerifyTLS}
	}
	return a
}
