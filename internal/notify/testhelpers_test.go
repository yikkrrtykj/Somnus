package notify

import (
	"context"
	"time"
)

// Helpers only the tests use.

// Dispatch claims and sends due pending deliveries using bounded concurrency.
func (s *Service) Dispatch(ctx context.Context, now time.Time) error {
	return s.dispatch(ctx, now, nil)
}
