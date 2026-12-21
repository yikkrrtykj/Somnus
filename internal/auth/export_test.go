package auth

// SetLoginHook installs a test hook on s (see Service.loginHook).
func SetLoginHook(s *Service, hook func(stage string)) { s.loginHook = hook }

// AccountInflight reports reserved, unfinished attempts for a known user.
func AccountInflight(s *Service, username string) int { return s.guard.inflightFor(username, true) }

// GuardSizes reports the bounded login-protection tables.
func GuardSizes(s *Service) (accounts, unknown, clients int) { return s.guard.sizes() }

// inflightFor reports reserved attempts for name.
func (g *guard) inflightFor(name string, known bool) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	if st := g.table(known)[name]; st != nil {
		return st.inflight
	}
	return 0
}

// sizes reports table sizes.
func (g *guard) sizes() (accounts, unknown, clients int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.accounts), len(g.unknown), len(g.clients)
}

// AuditBudgetStats reports pending summary state.
type AuditBudgetStats struct {
	PendingKeys   int   `json:"pending_keys"`
	Overflow      int64 `json:"overflow"`
	FlushFailures int64 `json:"flush_failures"`
}

// BudgetStats returns the current audit budget counters.
func BudgetStats(s *Service) AuditBudgetStats {
	b := s.budget
	b.mu.Lock()
	defer b.mu.Unlock()
	return AuditBudgetStats{PendingKeys: len(b.summaries), Overflow: b.overflow, FlushFailures: b.flushFailures}
}
