// Package bus is a small publish/subscribe contract for fanning live events
// out between the replicas of a service (and from there to clients, e.g.
// over SSE). Drivers: membus (single process, in this module) and natsbus
// (core NATS, in kit/natsx); both pass bustest.Run.
//
// Delivery is at-most-once and unordered across subjects: keep the truth in
// a store and let an event only say "this changed, here is its new form".
package bus

import "context"

// Subjects are dot separated, NATS style. Wildcards in Subscribe:
// "*" matches one token, ">" matches the rest.
//
//	app.events.<tenant>.<event type>
//	app.jobs.wake
type Bus interface {
	Publish(ctx context.Context, subject string, data []byte) error
	// Subscribe calls handler on its own goroutine per subscription, in order.
	// A slow handler must not block Publish: drivers drop for that subscriber
	// when its buffer (>= 256 messages) is full.
	Subscribe(subject string, handler func(subject string, data []byte)) (Subscription, error)
	Ping(ctx context.Context) error
	Close() error
}

type Subscription interface {
	Unsubscribe() error
}
