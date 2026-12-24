package collect

import "slices"

// recordModel keeps the hardware model a run read. It is called before the
// observation is submitted, so a device that is new in the inventory has
// its model already. A run that found none keeps the one before.
func (e *Engine) recordModel(ws, address, model string) {
	if model == "" {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.models[ws+"|"+address] = model
}

// Model is the hardware model of the device at address, "" when none was
// read.
func (e *Engine) Model(ws, address string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.models[ws+"|"+address]
}

// Unit reports whether address is one unit of a firewall pair.
func (e *Engine) Unit(ws, address string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.ContainsFunc(e.active[ws].Targets, func(t Target) bool { return t.Unit && t.Address.String() == address })
}
