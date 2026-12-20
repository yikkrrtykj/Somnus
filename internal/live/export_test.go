package live

// Subscribe registers a subscriber with a queue of size buf and returns it
// with the last event number at subscription.
func (c *Composer) Subscribe(ws string, buf int) (*Subscriber, uint64, error) {
	s, _, _, n, err := c.SubscribeWithSnapshot(ws, buf)
	return s, n, err
}
