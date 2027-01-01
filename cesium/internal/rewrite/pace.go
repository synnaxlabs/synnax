// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package rewrite

import (
	"context"
	"sync"
	"time"

	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/telem"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
)

// NewFileCost is what a new file counts as in the limiter of the new files. The syncs
// that make a file durable hold up those of the live writers, whatever its size.
const NewFileCost = 4 << 20

// Limiter is a budget that the owners of the background work of an engine share: one
// for the bytes they read, and one for the files they make. Each owner counts its work,
// so together they take at most rate bytes a second on clock. It is safe for concurrent
// use.
type Limiter struct {
	clock xtime.Clock
	mu    sync.Mutex
	rate  float64
	// next is when the work counted so far fits the rate.
	next time.Time
}

// NewLimiter returns a limiter of rate bytes a second on clock.
func NewLimiter(clock xtime.Clock, rate telem.Size) *Limiter {
	return &Limiter{clock: clock, rate: float64(rate)}
}

// setRate sets the rate of the work that a later Reserve counts.
func (l *Limiter) setRate(rate telem.Size) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.rate = float64(rate)
}

// Reserve counts n bytes of work that the caller did, and returns when the work counted
// so far fits the rate. The caller waits until then before it does more.
func (l *Limiter) Reserve(n int64) time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	if now := l.clock.Now(); l.next.Before(now) {
		l.next = now
	}
	l.next = l.next.Add(time.Duration(float64(n) / l.rate * float64(time.Second)))
	return l.next
}

// Pacer paces the work of one background owner by a limiter that the owners share.
type Pacer struct {
	clock xtime.Clock
	Limit *Limiter
	fire  func()
	fired chan struct{}
}

// NewPacer returns a pacer of one owner that shares limit.
func NewPacer(clock xtime.Clock, limit *Limiter) *Pacer {
	p := &Pacer{clock: clock, Limit: limit, fired: make(chan struct{}, 1)}
	p.fire = func() { p.fired <- struct{}{} }
	return p
}

// Pace counts n bytes of work in the limiter, and waits until the work fits its rate.
// It returns the error of ctx, even when the work fits at once.
func (p *Pacer) Pace(ctx context.Context, n int64) error {
	return p.Wait(ctx, p.Limit.Reserve(n))
}

// Wait waits until at on the clock. It returns the error of ctx, even when at has
// passed.
func (p *Pacer) Wait(ctx context.Context, at time.Time) error {
	if !at.After(p.clock.Now()) {
		return ctx.Err()
	}
	t := p.clock.RunAt(at, p.fire)
	select {
	case <-p.fired:
		return nil
	case <-ctx.Done():
		if !t.Stop() {
			<-p.fired
		}
		return ctx.Err()
	}
}

var _ config.Config[GCConfig] = GCConfig{}

// GCConfig configures the background work that frees space.
type GCConfig struct {
	// TryInterval is the time that the check of the converted segments waits before it
	// tries again a cut that a claim held back.
	//
	// [OPTIONAL] Default: 30 seconds
	TryInterval time.Duration
	// Threshold is the minimum tombstone proportion of the Filesize to trigger a GC.
	// Must be in (0, 1]. Zero takes the default, so set a small positive value instead.
	//
	// [OPTIONAL] Default: 0.2
	Threshold float32
	// Rate is the most bytes a second that the background reads of the pointer log
	// layout take together: the encoding of the sealed segments, the rewrites of the
	// segments that pass Threshold, and the check of the converted segments. It also
	// limits the files that this work makes, each of which counts as 4 MiB. A copy of a
	// segment that passes Threshold does not count. While samples wait for their
	// encoding, the limit grows, up to MaxRate: by as much as encodes them in 1,024
	// seconds.
	//
	// [OPTIONAL] Default: 16 MiB
	Rate telem.Size
	// MaxRate is the most that Rate grows to. A Rate above it counts as MaxRate.
	//
	// [OPTIONAL] Default: 4 times Rate
	MaxRate telem.Size
	// Waiting is the most memory that the records of the segments that wait for their
	// encoding may take. Past it, those with the most pointers stay as they are.
	//
	// [OPTIONAL] Default: 16 MiB
	Waiting telem.Size
	// EncodingDisabled leaves sealed segments as they are. Those that wait keep their
	// place for a later open with encoding, up to the limit of Waiting. A rewrite of an
	// encoded segment that passes Threshold still encodes its copy.
	//
	// [OPTIONAL] Default: false
	EncodingDisabled *bool
}

// Override implements config.Config.
func (cfg GCConfig) Override(other GCConfig) GCConfig {
	cfg.TryInterval = override.Numeric(cfg.TryInterval, other.TryInterval)
	cfg.Threshold = override.Numeric(cfg.Threshold, other.Threshold)
	cfg.Rate = override.Numeric(cfg.Rate, other.Rate)
	cfg.MaxRate = override.Numeric(cfg.MaxRate, other.MaxRate)
	cfg.Waiting = override.Numeric(cfg.Waiting, other.Waiting)
	cfg.EncodingDisabled = override.Nil(cfg.EncodingDisabled, other.EncodingDisabled)
	return cfg
}

// Validate implements config.Config.
func (cfg GCConfig) Validate() error {
	v := validate.New()
	v.Positive("gc_try_interval", cfg.TryInterval)
	v.Positive("gc_threshold", cfg.Threshold)
	v.Positive("gc_rate", cfg.Rate)
	v.Positive("gc_max_rate", cfg.MaxRate)
	v.Positive("gc_waiting", cfg.Waiting)
	v.NotNil("gc_encoding_disabled", cfg.EncodingDisabled)
	return v.Error()
}
