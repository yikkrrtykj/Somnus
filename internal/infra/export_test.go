package infra

// RetainedSamples returns the total raw samples currently retained across all Workspaces.
func (r *Runtime) RetainedSamples() int {
	r.budgetMu.Lock()
	defer r.budgetMu.Unlock()
	return r.globalRetained
}
