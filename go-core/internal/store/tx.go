package store

import "context"

// WithTx is a driver-neutral convenience wrapper. The Store method supplies
// the transaction-scoped implementation to the callback.
func WithTx(ctx context.Context, s Store, fn func(Store) error) error { return s.WithTx(ctx, fn) }
