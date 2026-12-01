package pipeline

import "context"

// Worker is one independent loop. A worker claims work from the database,
// finishes it, and asks again. Workers never call each other.
//
// A worker that starts a unit of work calls app.beginWork first and defers
// app.endWork. That reservation is what makes Reload wait until no rip,
// encode, or publish is in progress.
type Worker interface {
	Name() string
	Run(ctx context.Context) error
}

// idle blocks until ctx ends. Stub workers use it while their claim loop is
// not implemented, so that the server can start and the shape of the
// application can be exercised.
func idle(ctx context.Context) error {
	<-ctx.Done()
	return nil
}
