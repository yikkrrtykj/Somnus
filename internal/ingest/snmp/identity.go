package snmp

import "context"

// SystemIdentity is what tells one device kind from another before the
// device is collected (switch discovery).
type SystemIdentity struct {
	SysDescr, SysObjectID, SysName string
	// SysServices is 0 when the agent does not report it.
	SysServices int64
}

// Identity reads the identity with one GET.
func (s *Session) Identity(ctx context.Context) (SystemIdentity, error) {
	var id SystemIdentity
	vals, err := s.Get(ctx, []OID{oidSysDescr, oidSysObjectID, oidSysName, oidSysServices})
	if err != nil {
		return id, classify(ctx, err)
	}
	id.SysDescr, _ = vals[oidSysDescr.String()].AsString()
	id.SysObjectID, _ = vals[oidSysObjectID.String()].AsString()
	id.SysName, _ = vals[oidSysName.String()].AsString()
	id.SysServices, _ = vals[oidSysServices.String()].AsInt()
	return id, nil
}
