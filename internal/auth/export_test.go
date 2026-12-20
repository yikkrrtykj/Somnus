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
