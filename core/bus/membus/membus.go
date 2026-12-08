// Package membus is the single-process driver of bus.Bus.
package membus

import (
	"context"
	"strings"
	"sync"

	"github.com/hblabs-co/kit/core/bus"
)

const buffer = 1024

type msg struct {
	subject string
	data    []byte
}

type sub struct {
	b       *Bus
	pattern []string
	ch      chan msg
	once    sync.Once
}

type Bus struct {
	mu   sync.RWMutex
	subs map[*sub]struct{}
}

func New() *Bus { return &Bus{subs: map[*sub]struct{}{}} }

var _ bus.Bus = (*Bus)(nil)

// Matches implements NATS subject matching ("*" one token, ">" the rest).
func Matches(pattern, subject []string) bool {
	for i, p := range pattern {
		if p == ">" {
			return i < len(subject)
		}
		if i >= len(subject) || (p != "*" && p != subject[i]) {
			return false
		}
	}
	return len(pattern) == len(subject)
}

func (b *Bus) Publish(_ context.Context, subject string, data []byte) error {
	tokens := strings.Split(subject, ".")
	cp := append([]byte(nil), data...)
	b.mu.RLock()
	defer b.mu.RUnlock()
	for s := range b.subs {
		if Matches(s.pattern, tokens) {
			select {
			case s.ch <- msg{subject, cp}:
			default: // slow subscriber: drop
			}
		}
	}
	return nil
}

func (b *Bus) Subscribe(subject string, handler func(string, []byte)) (bus.Subscription, error) {
	s := &sub{b: b, pattern: strings.Split(subject, "."), ch: make(chan msg, buffer)}
	b.mu.Lock()
	b.subs[s] = struct{}{}
	b.mu.Unlock()
	go func() {
		for m := range s.ch {
			handler(m.subject, m.data)
		}
	}()
	return s, nil
}

func (s *sub) Unsubscribe() error {
	s.once.Do(func() {
		s.b.mu.Lock()
		delete(s.b.subs, s)
		s.b.mu.Unlock()
		close(s.ch)
	})
	return nil
}

func (b *Bus) Ping(context.Context) error { return nil }

func (b *Bus) Close() error {
	b.mu.RLock()
	all := make([]*sub, 0, len(b.subs))
	for s := range b.subs {
		all = append(all, s)
	}
	b.mu.RUnlock()
	for _, s := range all {
		_ = s.Unsubscribe()
	}
	return nil
}
