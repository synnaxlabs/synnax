// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package breaker spaces out the retries of a caller with an exponential backoff. It
// stops the retries after a maximum count or when the context is canceled.
package breaker

import (
	"context"
	"time"

	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/override"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
)

// InfiniteRetries lifts the retry limit: a breaker configured with it keeps waiting for
// as long as the context passed to Wait is live.
const InfiniteRetries = -1

// Config configures a Breaker.
type Config struct {
	// BaseInterval is the interval of time waited on the first time Wait is called on
	// the breaker. This interval keeps growing at an exponential rate set by Scale.
	//
	// [OPTIONAL] - Defaults to 1s.
	BaseInterval time.Duration
	// Scale is the multiplicative rate by which the timeout interval grows with each
	// call to Wait. For example, if set at 2, the second call to Wait will wait 2x
	// longer than the first, the third will wait 4x, etc.
	//
	// [OPTIONAL] - Defaults to 1.
	Scale float64
	// MaxInterval caps the interval that Scale grows. Zero applies no cap.
	//
	// [OPTIONAL] - Defaults to 0.
	MaxInterval time.Duration
	// MaxRetries is how many calls to Wait are allowed. Once a breaker reaches this
	// number, Wait no longer waits and returns false. Set it to InfiniteRetries to
	// lift the limit.
	//
	// [OPTIONAL] - Defaults to 0.
	MaxRetries int
	// Clock is the time source Wait blocks against.
	//
	// [OPTIONAL] - Defaults to xtime.Real.
	Clock xtime.Clock
}

// Override returns c with any non-zero fields of o applied on top.
func (c Config) Override(o Config) Config {
	c.BaseInterval = override.Numeric(c.BaseInterval, o.BaseInterval)
	c.MaxRetries = override.Numeric(c.MaxRetries, o.MaxRetries)
	c.Scale = override.Numeric(c.Scale, o.Scale)
	c.MaxInterval = override.Numeric(c.MaxInterval, o.MaxInterval)
	c.Clock = override.Nil(c.Clock, o.Clock)
	return c
}

// Validate returns an error if c contains invalid values.
func (c Config) Validate() error {
	v := validate.New()
	v.GreaterThanEq("base_interval", c.BaseInterval, 0)
	v.GreaterThanEq("max_retries", c.MaxRetries, InfiniteRetries)
	v.GreaterThanEq("scale", c.Scale, 1)
	v.Ternary(
		"max_interval",
		c.MaxInterval != 0 && c.MaxInterval < c.BaseInterval,
		"must be zero or at least base_interval",
	)
	v.NotNil("clock", c.Clock)
	return v.Error()
}

var _ config.Config[Config] = Config{}

// Breaker waits an exponentially growing interval between retries, giving up once it
// reaches MaxRetries or the context passed to Wait is canceled. A Breaker is not safe
// for concurrent use.
type Breaker struct {
	cfg          Config
	currInterval time.Duration
	retryCount   int
}

// NewBreaker creates a new breaker with the given configuration.
func NewBreaker(configs ...Config) (Breaker, error) {
	cfg, err := config.New(
		Config{BaseInterval: time.Second, Scale: 1, Clock: xtime.Real},
		configs...,
	)
	if err != nil {
		return Breaker{}, err
	}
	b := Breaker{cfg: cfg}
	b.Reset()
	return b, nil
}

// Wait waits an exponentially increasing amount of time each time it is called, and
// returns true once the wait ends. It returns false without waiting when the breaker
// reached its maximum retry count, and returns false as soon as ctx is canceled.
func (b *Breaker) Wait(ctx context.Context) bool { return b.WaitOr(ctx, nil) }

// WaitOr waits as Wait does, but no longer than until wake closes. It then returns
// true,
// and the next wait starts at the base interval again. A nil wake never closes.
func (b *Breaker) WaitOr(ctx context.Context, wake <-chan struct{}) bool {
	if ctx.Err() != nil ||
		b.cfg.MaxRetries != InfiniteRetries && b.retryCount == b.cfg.MaxRetries {
		return false
	}

	fired := make(chan struct{})
	deadline := b.cfg.Clock.Now().Add(b.currInterval)
	timer := b.cfg.Clock.RunAt(deadline, func() { close(fired) })
	select {
	case <-fired:
	case <-wake:
		timer.Stop()
		b.Reset()
		return ctx.Err() == nil
	case <-ctx.Done():
		timer.Stop()
		return false
	}
	b.currInterval = time.Duration(float64(b.currInterval) * b.cfg.Scale)
	if b.cfg.MaxInterval != 0 && b.currInterval > b.cfg.MaxInterval {
		b.currInterval = b.cfg.MaxInterval
	}
	b.retryCount++
	return true
}

// Reset resets the breaker to the base interval and to have 0 retries.
func (b *Breaker) Reset() { b.currInterval = b.cfg.BaseInterval; b.retryCount = 0 }
