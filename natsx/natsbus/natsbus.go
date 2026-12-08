// Package natsbus is the NATS driver of bus.Bus , for a service
// that runs more than one replica. It uses core NATS publish/subscribe on a
// kit/natsx connection: no JetStream, no persistence, at-most-once, which is
// all the bus contract asks for (the store is the truth).
package natsbus

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	natsio "github.com/nats-io/nats.go"

	"github.com/hblabs-co/kit/natsx"

	"github.com/hblabs-co/kit/core/bus"
)

// EnvTestURL points the integration tests at a NATS server, e.g.
// nats://localhost:4222. Without it they are skipped. Services do not
// read it.
const EnvTestURL = "KIT_TEST_NATS_URL"

const (
	// A subscription buffers this much for a slow handler; beyond it the
	// client drops messages for that subscription only.
	pendingMsgs  = 8192
	pendingBytes = 64 << 20

	flushTimeout = 5 * time.Second
)

type Options struct {
	// URL is the NATS server, e.g. nats://localhost:4222.
	URL string
	// Name shows up in the server's connection list. Empty = natsx's default.
	Name string
}

// Bus implements bus.Bus. Create it with Connect.
type Bus struct {
	nx   *natsx.Bus
	conn *natsio.Conn
	once sync.Once
	err  error
}

var _ bus.Bus = (*Bus)(nil)

// Connect dials the server. The connection reconnects by itself for as long
// as the bus is open; messages published while it is down are lost for the
// subscribers (and buffered by the client up to its reconnect buffer).
func Connect(ctx context.Context, opts Options) (*Bus, error) {
	if opts.URL == "" {
		return nil, errors.New("natsbus: empty URL")
	}
	nx, err := natsx.Connect(ctx, natsx.Options{URL: opts.URL, Name: opts.Name})
	if err != nil {
		return nil, fmt.Errorf("natsbus: %w", err)
	}
	return &Bus{nx: nx, conn: nx.Conn()}, nil
}

func (b *Bus) Publish(_ context.Context, subject string, data []byte) error {
	// The client copies data into its write buffer before returning.
	if err := b.conn.Publish(subject, data); err != nil {
		return fmt.Errorf("natsbus: publish %s: %w", subject, err)
	}
	return nil
}

type subscription struct {
	sub  *natsio.Subscription
	once sync.Once
	err  error
}

// Subscribe registers the handler and returns once the server knows about
// the subscription, so a message published afterwards on any connection is
// delivered. NATS runs one goroutine per subscription, in order.
func (b *Bus) Subscribe(subject string, handler func(subject string, data []byte)) (bus.Subscription, error) {
	sub, err := b.conn.Subscribe(subject, func(m *natsio.Msg) { handler(m.Subject, m.Data) })
	if err != nil {
		return nil, fmt.Errorf("natsbus: subscribe %s: %w", subject, err)
	}
	if err := sub.SetPendingLimits(pendingMsgs, pendingBytes); err != nil {
		_ = sub.Unsubscribe()
		return nil, fmt.Errorf("natsbus: subscribe %s: %w", subject, err)
	}
	if err := b.conn.FlushTimeout(flushTimeout); err != nil {
		_ = sub.Unsubscribe()
		return nil, fmt.Errorf("natsbus: subscribe %s: %w", subject, err)
	}
	return &subscription{sub: sub}, nil
}

// Unsubscribe is idempotent and also fine after the bus was closed.
func (s *subscription) Unsubscribe() error {
	s.once.Do(func() {
		err := s.sub.Unsubscribe()
		if err != nil && !errors.Is(err, natsio.ErrConnectionClosed) && !errors.Is(err, natsio.ErrBadSubscription) {
			s.err = fmt.Errorf("natsbus: unsubscribe: %w", err)
		}
	})
	return s.err
}

// Ping makes a round trip to the server.
func (b *Bus) Ping(ctx context.Context) error {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, flushTimeout)
		defer cancel()
	}
	if err := b.conn.FlushWithContext(ctx); err != nil {
		return fmt.Errorf("natsbus: ping: %w", err)
	}
	return nil
}

// Close sends what is still buffered and closes the connection, which ends
// all subscriptions. It is safe to call more than once.
func (b *Bus) Close() error {
	b.once.Do(func() {
		if b.conn.IsConnected() {
			_ = b.conn.FlushTimeout(flushTimeout)
		}
		b.err = b.nx.Drain(context.Background())
	})
	return b.err
}
