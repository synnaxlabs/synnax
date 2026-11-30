// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package controller

import (
	"slices"
	"sync"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

type (
	// State is the control State of a gate over a channel.
	State = control.State[channel.Key]
	// Transfer is a transfer of control over a channel.
	Transfer = control.Transfer[channel.Key]
)

// Config is the configuration for opening a controller.
type Config struct {
	alamos.Instrumentation
	// Key is the key of the channel that the controller controls. It names the channel
	// in control states and transfers.
	//
	// [REQUIRED]
	Key channel.Key
	// Concurrency specifies whether shared control is allowed over regions in the
	// controller.
	//
	// [OPTIONAL] Defaults to control.ConcurrencyExclusive.
	Concurrency control.Concurrency
}

var _ config.Config[Config] = Config{}

// Validate implements config.Config.
func (c Config) Validate() error {
	v := validate.New("controller")
	v.NonZero("key", c.Key)
	return v.Error()
}

// Override implements config.Config.
func (c Config) Override(other Config) Config {
	c.Key = override.Numeric(c.Key, other.Key)
	c.Concurrency = override.Numeric(c.Concurrency, other.Concurrency)
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	return c
}

// Controller controls access to one channel over discrete time regions. A Controller
// maintains a set of regions that occupy non-overlapping time ranges. If the controller
// is open with control.ConcurrencyExclusive, each region can only have one subject,
// managed by a Gate, controlling it at a single time. Each region manages an
// independent set of gates that bid for control over the channel using a mix of both
// first-come-first-serve precedence and specified control authorities
// (control.Authority).
type Controller struct {
	Config
	regions []*region
	mu      sync.RWMutex
}

// New creates a new Controller of the channel that cfg names.
func New(cfg Config) (*Controller, error) {
	cfg, err := config.New(Config{Concurrency: control.ConcurrencyExclusive}, cfg)
	if err != nil {
		return nil, err
	}
	return &Controller{Config: cfg}, nil
}

// GateConfig is the configuration for opening a gate.
type GateConfig struct {
	// ErrIfControlled indicates whether the controller should return an error if any
	// other gates are currently controlling the channel.
	//
	// [OPTIONAL] Defaults to false.
	ErrIfControlled *bool
	// ErrOnUnauthorizedOpen indicates whether the controller should return an error if
	// the gate does not immediately take control when it is opened.
	//
	// [OPTIONAL] Defaults to false.
	ErrOnUnauthorizedOpen *bool
	// Subject sets the identity of the gate, and names it in control states and
	// transfers.
	//
	// [REQUIRED]
	Subject control.Subject
	// TimeRange sets the time range for the gate. Any subsequent calls to OpenGate with
	// overlapping time ranges will bind themselves to the same control region.
	//
	// [REQUIRED]
	TimeRange telem.TimeRange
	// Authority sets the authority of the gate over the channel. Among the gates of a
	// region, the one with the highest authority is in control, and on a tie, the one
	// that opened first.
	//
	// [REQUIRED]
	Authority control.Authority
}

var _ config.Config[GateConfig] = GateConfig{}

func defaultGateConfig() GateConfig {
	return GateConfig{
		ErrIfControlled:       new(false),
		ErrOnUnauthorizedOpen: new(false),
	}
}

// Validate implements config.Config.
func (c GateConfig) Validate() error {
	v := validate.New("gate_config")
	v.NotEmptyString("subject.key", c.Subject.Key)
	v.NonZeroable("time_range", c.TimeRange)
	v.NotNil("err_if_controlled", c.ErrIfControlled)
	v.NotNil("err_on_unauthorized_open", c.ErrOnUnauthorizedOpen)
	return v.Error()
}

// Override implements config.Config.
func (c GateConfig) Override(other GateConfig) GateConfig {
	c.Authority = override.Numeric(c.Authority, other.Authority)
	c.Subject.Key = override.String(c.Subject.Key, other.Subject.Key)
	c.Subject.Name = override.String(c.Subject.Name, other.Subject.Name)
	c.TimeRange.Start = override.Numeric(c.TimeRange.Start, other.TimeRange.Start)
	c.TimeRange.End = override.Numeric(c.TimeRange.End, other.TimeRange.End)
	c.ErrIfControlled = override.Nil(c.ErrIfControlled, other.ErrIfControlled)
	c.ErrOnUnauthorizedOpen = override.Nil(
		c.ErrOnUnauthorizedOpen,
		other.ErrOnUnauthorizedOpen,
	)
	return c
}

// LeadingState returns the current control State of the leading region in the
// controller. Returns nil if no regions are under control.
func (c *Controller) LeadingState() *State {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if len(c.regions) == 0 {
		return nil
	}
	return c.regions[0].state()
}

// HolderAt returns the subject that controls the first region that tr reaches and that
// self has no gate in, with the time range of that region. It returns false when there
// is no such region.
func (c *Controller) HolderAt(
	tr telem.TimeRange,
	self control.Subject,
) (control.Subject, telem.TimeRange, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	for _, reg := range c.regions {
		if !reg.timeRange.OverlapsWith(tr) {
			continue
		}
		if holder, ok := reg.holderUnless(self); ok {
			return holder, reg.timeRange, true
		}
	}
	return control.Subject{}, telem.TimeRange{}, false
}

// OpenGate opens a new gate for the region occupying the specified time range. If the
// region exists, the new gate joins its authority chain. If not, OpenGate creates the
// region.
func (c *Controller) OpenGate(cfg GateConfig) (g *Gate, t Transfer, err error) {
	if cfg, err = config.New(defaultGateConfig(), cfg); err != nil {
		return g, t, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	var joined *region
	for _, reg := range c.regions {
		if !reg.timeRange.OverlapsWith(cfg.TimeRange) {
			continue
		}
		// v1 optimization: one writer can only overlap with one region at any given
		// time.
		if joined != nil {
			err = errors.Newf(
				"encountered multiple control regions for time range %s",
				cfg.TimeRange,
			)
			c.L.DPanic(err.Error())
			return nil, t, err
		}
		joined = reg
	}
	if joined == nil {
		joined = c.unsafeInsertRegion(cfg.TimeRange)
	}
	return joined.open(cfg)
}

func (c *Controller) unsafeInsertRegion(t telem.TimeRange) *region {
	r := &region{gates: make(set.Set[*Gate]), timeRange: t, controller: c}
	pos, _ := slices.BinarySearchFunc(c.regions, r, func(a, b *region) int {
		return int(a.timeRange.Start - b.timeRange.Start)
	})
	c.regions = slices.Insert(c.regions, pos, r)
	return r
}

func (c *Controller) unsafeRemove(r *region) {
	c.regions = slices.DeleteFunc(c.regions, func(reg *region) bool {
		return reg == r
	})
}
