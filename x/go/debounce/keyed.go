// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package debounce coalesces rapid triggers of each key into one callback, with a cap
// on the total delay and cancellation of the callback that a new fire supersedes.
package debounce

import (
	"context"
	"maps"
	"runtime/pprof"
	"sync"
	"time"

	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/lifetime"
	"github.com/synnaxlabs/x/override"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
)

// KeyedConfig configures a Keyed debouncer.
type KeyedConfig[K comparable] struct {
	// Delay is the trailing-edge delay after a key's last trigger before its callback
	// fires.
	//
	// [REQUIRED]
	Delay time.Duration
	// MaxDelay caps the total time from a key's first unprocessed trigger to callback
	// invocation.
	//
	// [OPTIONAL] - defaults to 0.
	MaxDelay time.Duration
	// Clock is the time source used both for MaxDelay tracking and for scheduling the
	// shared timer.
	//
	// [OPTIONAL] - defaults to xtime.Real.
	Clock xtime.Clock
	// Callback is called once per fired key, on a child of the ctx of Run. One
	// callback runs at a time. A new fire of a key cancels the ctx of its waiting or
	// running callback.
	//
	// [REQUIRED]
	Callback func(context.Context, K)
}

var _ config.Config[KeyedConfig[int]] = KeyedConfig[int]{}

// Override returns c with any non-zero fields of other applied on top.
func (c KeyedConfig[K]) Override(other KeyedConfig[K]) KeyedConfig[K] {
	c.Delay = override.Numeric(c.Delay, other.Delay)
	c.MaxDelay = override.Numeric(c.MaxDelay, other.MaxDelay)
	c.Clock = override.Nil(c.Clock, other.Clock)
	c.Callback = override.Nil(c.Callback, other.Callback)
	return c
}

// Validate returns an error if c contains invalid values.
func (c KeyedConfig[K]) Validate() error {
	v := validate.New()
	v.GreaterThan("delay", c.Delay, 0)
	v.GreaterThanEq("max_delay", c.MaxDelay, 0)
	v.NotNil("clock", c.Clock)
	v.NotNil("callback", c.Callback)
	return v.Error()
}

// Keyed coalesces rapid per-key triggers into a single callback invocation per key.
// Its Run owns the timer and the callbacks. A trigger before Run starts fires once Run
// starts.
type Keyed[K comparable] struct {
	cfg   KeyedConfig[K]
	guard lifetime.Guard
	wake  chan struct{}
	// mu guards stopped and pending.
	mu      sync.Mutex
	stopped bool
	pending map[K]window
}

var (
	// ErrStopped is the error of a Trigger after Run stops.
	ErrStopped    = errors.New("debounce: stopped")
	errSuperseded = errors.New("debounce: superseded by a new trigger")
)

// window is a key's pending fire. fireAt slides forward with each trigger; capAt
// bounds it, measured from the key's first unprocessed trigger.
type window struct {
	fireAt time.Time
	capAt  time.Time
}

// running is a callback that Run started.
type running struct {
	cancel context.CancelCauseFunc
	done   chan struct{}
}

// finished reports whether the callback has returned.
func (r running) finished() bool {
	select {
	case <-r.done:
		return true
	default:
		return false
	}
}

// NewKeyed creates a Keyed from the merged set of configs. It starts nothing: the owner
// calls Run. It returns an error if the resulting KeyedConfig fails validation.
func NewKeyed[K comparable](configs ...KeyedConfig[K]) (*Keyed[K], error) {
	cfg, err := config.New(KeyedConfig[K]{Clock: xtime.Real}, configs...)
	if err != nil {
		return nil, err
	}
	return &Keyed[K]{
		cfg:     cfg,
		wake:    make(chan struct{}, 1),
		pending: make(map[K]window),
	}, nil
}

// Trigger schedules key's callback after Delay, superseding key's pending fire. It
// returns ErrStopped after Run stops.
func (k *Keyed[K]) Trigger(key K) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.stopped {
		return ErrStopped
	}
	now := k.cfg.Clock.Now()
	w, ok := k.pending[key]
	if !ok && k.cfg.MaxDelay > 0 {
		w.capAt = now.Add(k.cfg.MaxDelay)
	}
	w.fireAt = now.Add(k.cfg.Delay)
	if !w.capAt.IsZero() && w.fireAt.After(w.capAt) {
		w.fireAt = w.capAt
	}
	k.pending[key] = w
	k.poke()
	return nil
}

// Forget discards key's pending fire. It does not interrupt a running callback.
func (k *Keyed[K]) Forget(key K) {
	k.mu.Lock()
	defer k.mu.Unlock()
	delete(k.pending, key)
}

// Run fires the callbacks of triggered keys until ctx ends. It then discards pending
// fires, cancels the running callbacks with the cause of ctx, waits for them, and
// returns nil. A second Run returns an error.
func (k *Keyed[K]) Run(ctx context.Context) error {
	if err := k.guard.Begin(); err != nil {
		return err
	}
	defer k.guard.End()
	pprof.Do(ctx, pprof.Labels("routine", "debounce.keyed"), k.run)
	return nil
}

// poke wakes Run without blocking; a full wake channel already guarantees a pending
// wakeup.
func (k *Keyed[K]) poke() {
	select {
	case k.wake <- struct{}{}:
	default:
	}
}

func (k *Keyed[K]) run(ctx context.Context) {
	var (
		timer     xtime.Timer
		wg        sync.WaitGroup
		callbacks = make(map[K]running)
		// slot holds the one callback that runs.
		slot = make(chan struct{}, 1)
	)
	defer func() {
		k.mu.Lock()
		k.stopped = true
		clear(k.pending)
		k.mu.Unlock()
		if timer != nil {
			timer.Stop()
		}
		wg.Wait()
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case <-k.wake:
		}
		due, next := k.collect()
		if timer != nil {
			timer.Stop()
			timer = nil
		}
		if !next.IsZero() {
			timer = k.cfg.Clock.RunAt(next, k.poke)
		}
		maps.DeleteFunc(callbacks, func(_ K, r running) bool { return r.finished() })
		for _, key := range due {
			prev, ok := callbacks[key]
			if ok {
				prev.cancel(errSuperseded)
			}
			cbCtx, cancel := context.WithCancelCause(ctx)
			r := running{cancel: cancel, done: make(chan struct{})}
			callbacks[key] = r
			wg.Go(func() {
				defer close(r.done)
				defer cancel(nil)
				if ok {
					<-prev.done
				}
				select {
				case slot <- struct{}{}:
				case <-cbCtx.Done():
					return
				}
				defer func() { <-slot }()
				k.cfg.Callback(cbCtx, key)
			})
		}
	}
}

// collect pops the keys whose deadlines have passed and returns the earliest remaining
// deadline, or zero when none remains.
func (k *Keyed[K]) collect() (due []K, next time.Time) {
	k.mu.Lock()
	defer k.mu.Unlock()
	now := k.cfg.Clock.Now()
	for key, w := range k.pending {
		if !w.fireAt.After(now) {
			due = append(due, key)
			delete(k.pending, key)
		} else if next.IsZero() || w.fireAt.Before(next) {
			next = w.fireAt
		}
	}
	return due, next
}
