package system

import (
	"context"
	"fmt"

	"github.com/hblabs-co/kit/core/log"
)

// Loop adapts a blocking run(ctx) (a scheduler, a poller, a consumer) to a
// module for RunForever: Register starts it on its own goroutine, Shutdown
// waits until it has returned. run must return when ctx ends; an error
// before that is logged.
//
//	system.RunForever(ctx, server, system.Loop("engine", engine.Start))
func Loop(name string, run func(context.Context) error) ShutdownModule {
	return &loop{name: name, run: run}
}

type loop struct {
	name string
	run  func(context.Context) error
	done chan struct{}
}

func (l *loop) Register(ctx context.Context) error {
	l.done = make(chan struct{})
	go func() {
		defer close(l.done)
		if err := l.run(ctx); err != nil && ctx.Err() == nil {
			log.Error("background loop stopped", "loop", l.name, "err", err)
		}
	}()
	return nil
}

func (l *loop) Shutdown(ctx context.Context) error {
	if l.done == nil {
		return nil
	}
	select {
	case <-l.done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("%s loop did not stop: %w", l.name, ctx.Err())
	}
}

// Closer is a module that only releases something at shutdown (a store, a
// bus, a broker). Modules shut down in reverse order, so list a Closer
// before the modules that use what it closes.
func Closer(name string, close func(context.Context) error) ShutdownModule {
	return closer{name: name, close: close}
}

type closer struct {
	name  string
	close func(context.Context) error
}

func (closer) Register(context.Context) error { return nil }

func (c closer) Shutdown(ctx context.Context) error {
	if err := c.close(ctx); err != nil {
		return fmt.Errorf("close %s: %w", c.name, err)
	}
	return nil
}
