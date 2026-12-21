package sched

// RemoveWorkspace cancels and removes every task of a Workspace.
func (s *Scheduler) RemoveWorkspace(ws string) error { return s.Replace(ws, nil) }
