package wsconfig

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
)

// RemoveDevice takes one device address out of the Workspace configuration
// (the Feishu "确认删除" of a long-offline switch, V1 pending delete): its
// ICMP gateways and resource collection (infra) and its SNMP target
// (collection). Like ApplyDisplay it goes through the same transaction as
// every other change (authorisation, expected revision, draft, pre-flight,
// idempotent Apply, revision, audit and operation), composed on the server.
// Only those three lists change; a device the configuration does not name
// is refused, never an empty change.

// RemoveResult is the outcome: the entries removed and the operation.
type RemoveResult struct {
	Gateways, Resources, Targets int
	Operation                    *Operation
	Repeated                     bool
}

// ReasonDeviceNotConfigured: the address is in none of the lists.
const ReasonDeviceNotConfigured = "device_not_configured"

// PlanRemoveDevice returns the candidate without address and the counts,
// without writing anything (the dry run uses it too).
func PlanRemoveDevice(base Aggregate, address string) (Aggregate, RemoveResult, error) {
	var res RemoveResult
	cand, err := cloneAggregate(base)
	if err != nil {
		return Aggregate{}, res, err
	}
	if cand.Infra, err = dropByAddress(cand.Infra, address, &res.Gateways, "gateways"); err != nil {
		return Aggregate{}, res, err
	}
	if cand.Infra, err = dropByAddress(cand.Infra, address, &res.Resources, "resources"); err != nil {
		return Aggregate{}, res, err
	}
	if cand.Collection, err = dropByAddress(cand.Collection, address, &res.Targets, "targets"); err != nil {
		return Aggregate{}, res, err
	}
	if res.Gateways+res.Resources+res.Targets == 0 {
		return Aggregate{}, res, apperr.Reasoned(apperr.CodeConflict, ReasonDeviceNotConfigured, "the device is not in the configuration", map[string]any{"address": address})
	}
	return cand, res, nil
}

// dropByAddress removes the entries of section[list] whose "address" is
// address, keeping every other key and entry byte for byte.
func dropByAddress(section json.RawMessage, address string, n *int, list string) (json.RawMessage, error) {
	if len(section) == 0 {
		return section, nil
	}
	var m map[string]json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(section))
	dec.UseNumber()
	if err := dec.Decode(&m); err != nil {
		return nil, err
	}
	raw, ok := m[list]
	if !ok || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return section, nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, err
	}
	kept := items[:0:0]
	for _, it := range items {
		var a struct {
			Address string `json:"address"`
		}
		if json.Unmarshal(it, &a) == nil && a.Address == address {
			*n++
			continue
		}
		kept = append(kept, it)
	}
	if len(kept) == len(items) {
		return section, nil
	}
	b, err := json.Marshal(kept)
	if err != nil {
		return nil, err
	}
	m[list] = b
	return json.Marshal(m)
}

// RemoveDevice applies PlanRemoveDevice at the expected revision.
func (s *Service) RemoveDevice(ctx context.Context, g Guard, ws, address string, expectedRevision int, requestKey string) (RemoveResult, error) {
	if len(requestKey) < 8 || len(requestKey) > 128 {
		return RemoveResult{}, apperr.New(apperr.CodeBadRequest, "request_key must be 8-128 characters")
	}
	if op, ok, err := s.opByKey(ctx, g, ws, requestKey); err != nil || ok {
		if err != nil {
			return RemoveResult{}, err
		}
		return RemoveResult{Operation: &op, Repeated: true}, nil
	}
	base, rev, err := s.Active(ctx, ws)
	if err != nil {
		return RemoveResult{}, err
	}
	if expectedRevision > 0 && rev.Revision != expectedRevision {
		return RemoveResult{}, apperr.Reasoned(apperr.CodeConflict, ReasonRevisionConflict, "configuration revision changed",
			map[string]any{"expected": expectedRevision, "current": rev.Revision})
	}
	cand, res, err := PlanRemoveDevice(base, address)
	if err != nil {
		return res, err
	}
	body, err := Encode(cand)
	if err != nil {
		return res, err
	}
	d, err := s.SaveDraft(ctx, g, ws, SaveDraftRequest{BaseRevision: rev.Revision, Body: body})
	if err != nil {
		return res, err
	}
	pf, err := s.RunPreflight(ctx, g, ws, d.ID)
	if err != nil || !pf.OK {
		_ = s.DeleteDraft(ctx, g, ws, d.ID)
		if err != nil {
			return res, err
		}
		return res, apperr.Reasoned(apperr.CodeConflict, ReasonPreflightFailed, "the pre-flight did not pass", map[string]any{"checks": failedChecks(pf)})
	}
	op, repeated, err := s.Apply(ctx, g, ws, ApplyRequest{DraftID: d.ID, PreflightID: pf.ID, ExpectedRevision: rev.Revision, RequestKey: requestKey})
	if err != nil {
		_ = s.DeleteDraft(ctx, g, ws, d.ID)
		return res, err
	}
	res.Operation, res.Repeated = &op, repeated
	return res, nil
}
