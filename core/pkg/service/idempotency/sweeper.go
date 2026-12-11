// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package idempotency deletes the idempotency records of keyed creates once they
// expire.
package idempotency

import (
	"context"
	"time"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// DefaultTTL is how long an idempotency record lives by default. It covers most
// periods that a Driver spends offline before it retries an enrollment.
const DefaultTTL = 14 * 24 * time.Hour

// minInterval is the shortest time between two sweeps.
const minInterval = time.Second

// SweeperConfig is the configuration for creating a Sweeper.
type SweeperConfig struct {
	alamos.Instrumentation
	// DB holds the idempotency records.
	//
	// [REQUIRED]
	DB *gorp.DB
	// TTL is how long an idempotency record lives.
	//
	// [OPTIONAL] - Defaults to DefaultTTL.
	TTL time.Duration
	// Now returns the current time.
	//
	// [OPTIONAL] - Defaults to telem.Now.
	Now func() telem.TimeStamp
	// NewTicker returns a channel that delivers a tick on each interval and a function
	// that stops it.
	//
	// [OPTIONAL] - Defaults to a wrapper of time.NewTicker.
	NewTicker func(interval time.Duration) (ticks <-chan time.Time, stop func())
}

var (
	_                    config.Config[SweeperConfig] = SweeperConfig{}
	defaultSweeperConfig                              = SweeperConfig{
		TTL:       DefaultTTL,
		Now:       telem.Now,
		NewTicker: newTicker,
	}
)

func newTicker(interval time.Duration) (<-chan time.Time, func()) {
	t := time.NewTicker(interval)
	return t.C, t.Stop
}

// Override implements config.Config.
func (c SweeperConfig) Override(other SweeperConfig) SweeperConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.DB = override.Nil(c.DB, other.DB)
	c.TTL = override.Numeric(c.TTL, other.TTL)
	c.Now = override.Nil(c.Now, other.Now)
	c.NewTicker = override.Nil(c.NewTicker, other.NewTicker)
	return c
}

// Validate implements config.Config.
func (c SweeperConfig) Validate() error {
	v := validate.New("idempotency")
	v.NotNil("db", c.DB)
	v.Positive("ttl", c.TTL)
	v.NotNil("now", c.Now)
	v.NotNil("new_ticker", c.NewTicker)
	return v.Error()
}

// Sweeper deletes the idempotency records that are older than its TTL.
type Sweeper struct{ cfg SweeperConfig }

// NewSweeper creates a Sweeper. It returns an error when the configuration is invalid,
// such as a TTL that is not positive.
func NewSweeper(cfgs ...SweeperConfig) (*Sweeper, error) {
	cfg, err := config.New(defaultSweeperConfig, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Sweeper{cfg: cfg}, nil
}

// interval returns the time between two sweeps: a 24th of the TTL, and at least one
// second.
func (s *Sweeper) interval() time.Duration {
	return max(s.cfg.TTL/24, minInterval)
}

// sweep deletes the records older than the TTL.
func (s *Sweeper) sweep(ctx context.Context) error {
	before := s.cfg.Now().Add(-telem.TimeSpan(s.cfg.TTL))
	return s.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		_, err := gorp.SweepIdempotency(ctx, tx, before)
		return err
	})
}

// Run sweeps when it starts, then every 24th of the TTL, and at least every second,
// until ctx ends, then returns nil. It logs the error of a failed sweep and keeps
// running.
func (s *Sweeper) Run(ctx context.Context) error {
	ticks, stop := s.cfg.NewTicker(s.interval())
	defer stop()
	for {
		if err := s.sweep(ctx); err != nil && ctx.Err() == nil {
			s.cfg.L.Error("idempotency sweep failed", zap.Error(err))
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticks:
		}
	}
}
