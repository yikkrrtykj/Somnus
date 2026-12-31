package ping

import "context"

// NaturalLess compares like JavaScript's localeCompare(..., {numeric:
// true}) for the names that matter here: digit runs compare by value,
// other runes case-insensitively; ties fall back to byte order so the
// order is total.
func NaturalLess(a, b string) bool {
	if c := naturalCompare(a, b); c != 0 {
		return c < 0
	}
	return a < b
}

// Commit applies an answer under the ticket fence, enforcing an active Workspace.
func (s *CustomStore) Commit(ctx context.Context, tk Ticket, ans Answer, policy AddressPolicy) (DNSState, string, error) {
	return s.CommitWithFence(ctx, tk, ans, policy, nil)
}
