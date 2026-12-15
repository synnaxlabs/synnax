// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package claim tracks the time ranges that the writers of one channel hold. An open
// that is not bounded joins the region its time range reaches, and shares the region's
// resource. A claim holds no authority: every holder may use the resource. A hold keeps
// every writer off a time range until it releases.
package claim

import (
	"fmt"
	"slices"
	"sync"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// ErrHeld marks the refusal of an open, a hold, or a resize that reaches a time range
// another writer holds.
var ErrHeld = errors.New("held by another writer")

// HeldError refuses an open, a hold, or a resize that reaches a region or a hold. It
// matches ErrHeld, and a refused resize also matches validate.ErrValidation.
type HeldError struct {
	// TimeRange is the time range of the region or the hold.
	TimeRange telem.TimeRange
	// Holders holds the Config.Holder of each claim of the region, in no set order. It
	// is empty for a hold.
	Holders []any
	// Reached is the part of the refused time range that TimeRange holds.
	Reached telem.TimeRange
	resize  bool
}

// NewHeldError returns the refusal of refused, which a claim of timeRange with holders
// reaches. The refusal of a resize also matches validate.ErrValidation.
func NewHeldError(
	timeRange, refused telem.TimeRange,
	holders []any,
	resize bool,
) HeldError {
	return HeldError{
		TimeRange: timeRange,
		Holders:   holders,
		Reached:   refused.Intersection(timeRange),
		resize:    resize,
	}
}

// heldBy returns the refusal of tr, which r holds.
func heldBy[R any](r *region[R], tr telem.TimeRange, resize bool) HeldError {
	holders := make([]any, 0, len(r.claims))
	for c := range r.claims {
		holders = append(holders, c.holder)
	}
	return NewHeldError(r.timeRange, tr, holders, resize)
}

func (e HeldError) Error() string {
	if e.resize {
		return fmt.Sprintf(
			"time range %v: %v: %v",
			e.Reached,
			ErrHeld,
			validate.ErrValidation,
		)
	}
	return fmt.Sprintf("time range %v: %v", e.Reached, ErrHeld)
}

func (e HeldError) Unwrap() []error {
	if e.resize {
		return []error{ErrHeld, validate.ErrValidation}
	}
	return []error{ErrHeld}
}

// Config is the configuration of an open claim.
type Config[R any] struct {
	// Open opens the resource of a new region. Open runs only for the first claim of a
	// region, and with no lock held.
	//
	// [REQUIRED]
	Open func() (R, error)
	// TimeRange is the time range of the claim.
	//
	// [REQUIRED]
	TimeRange telem.TimeRange
	// Holder names the holder of the claim in a HeldError. The Set stores it and copies
	// it into HeldError, and never reads, compares, or orders by it.
	//
	// [OPTIONAL]
	Holder any
	// Bounded makes the claim cover only its time range, which grows only through
	// Reach. An open that is not bounded passes over a bounded claim.
	//
	// [OPTIONAL] Defaults to false.
	Bounded bool
}

// Set is the set of claims and holds on one channel. The zero value is ready to use,
// and a Set is safe for concurrent use.
type Set[R any] struct {
	regions []*region[R]
	holds   []*hold
	mu      sync.RWMutex
}

// Claim is the share of one writer in a region of a Set.
type Claim[R any] struct {
	region *region[R]
	holder any
}

type region[R any] struct {
	resource R
	set      *Set[R]
	claims   set.Set[*Claim[R]]
	// pending closes when the resource opens or fails to, or when the last claim closes
	// it. Guarded by set.mu.
	pending   chan struct{}
	timeRange telem.TimeRange
	bounded   bool
	// placed is true once MoveStart set the start of timeRange.
	placed bool
	// use serializes the holders of the region in Use.
	use sync.Mutex
}

type hold struct {
	timeRange telem.TimeRange
	// released closes when the hold releases.
	released chan struct{}
}

// Open opens a claim on cfg.TimeRange. It joins the region the time range reaches, or
// opens a new region with cfg.Open when there is none. It waits for a hold or a region
// that is opening or closing on the time range. It returns an error that wraps
// validate.ErrValidation when cfg.Open is nil or cfg.TimeRange is zero, an error that
// wraps ErrHeld when a bounded open reaches a claim or an open reaches two claims, and
// the error of cfg.Open when that fails.
func (s *Set[R]) Open(cfg Config[R]) (*Claim[R], error) {
	v := validate.New()
	v.NotNil("open", cfg.Open)
	v.NonZeroable("time_range", cfg.TimeRange)
	if err := v.Error(); err != nil {
		return nil, err
	}
	for {
		c, created, wait, err := s.joinOrCreate(cfg)
		if wait != nil {
			<-wait
			continue
		}
		if created != nil {
			return s.finishOpening(created, cfg)
		}
		return c, err
	}
}

func (s *Set[R]) joinOrCreate(cfg Config[R]) (
	c *Claim[R],
	created *region[R],
	wait <-chan struct{},
	err error,
) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h := s.holdAt(cfg.TimeRange); h != nil {
		return nil, nil, h.released, nil
	}
	var joined *region[R]
	for _, r := range s.regions {
		if (r.bounded && !cfg.Bounded) || !r.timeRange.OverlapsWith(cfg.TimeRange) {
			continue
		}
		if r.pending != nil {
			return nil, nil, r.pending, nil
		}
		if cfg.Bounded || joined != nil {
			return nil, nil, nil, heldBy(r, cfg.TimeRange, false)
		}
		joined = r
	}
	if joined == nil {
		return nil, s.insertOpening(cfg), nil, nil
	}
	return joined.add(cfg), nil, nil, nil
}

// finishOpening opens the resource of r and its first claim. It removes r when the
// resource fails to open or panics.
func (s *Set[R]) finishOpening(r *region[R], cfg Config[R]) (c *Claim[R], err error) {
	var (
		res    R
		opened bool
	)
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if opened {
			r.resource = res
			c = r.add(cfg)
		} else {
			s.remove(r)
		}
		r.wake()
	}()
	res, err = cfg.Open()
	opened = err == nil
	return nil, err
}

func (s *Set[R]) insertOpening(cfg Config[R]) *region[R] {
	r := &region[R]{
		set:       s,
		claims:    set.New[*Claim[R]](),
		timeRange: cfg.TimeRange,
		bounded:   cfg.Bounded,
		pending:   make(chan struct{}),
	}
	s.regions = append(s.regions, r)
	return r
}

func (s *Set[R]) remove(r *region[R]) {
	s.regions = slices.DeleteFunc(s.regions, func(o *region[R]) bool { return o == r })
}

// wake wakes the callers that wait for r. The caller must hold r.set.mu.
func (r *region[R]) wake() {
	close(r.pending)
	r.pending = nil
}

// add adds a claim of cfg to r. A claim that joins a placed region does not move its
// start back, since no holder writes before that start without MoveStart. The caller
// must hold r.set.mu.
func (r *region[R]) add(cfg Config[R]) *Claim[R] {
	c := &Claim[R]{region: r, holder: cfg.Holder}
	start := r.timeRange.Start
	r.timeRange = r.timeRange.Union(cfg.TimeRange)
	if r.placed {
		r.timeRange.Start = start
	}
	r.claims.Add(c)
	return c
}

// Hold keeps every writer off tr until release runs: an open that reaches tr waits
// until then. Hold waits for a hold or a region that is opening or closing on tr, and
// returns an error that wraps ErrHeld when tr reaches a claim. A caller that holds
// several time ranges at once must hold them in one fixed order, or two callers can
// wait on each other forever. The caller must run release once.
func (s *Set[R]) Hold(tr telem.TimeRange) (release func(), err error) {
	for {
		var wait <-chan struct{}
		if release, wait, err = s.hold(tr); wait == nil {
			return release, err
		}
		<-wait
	}
}

func (s *Set[R]) hold(
	tr telem.TimeRange,
) (release func(), wait <-chan struct{}, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h := s.holdAt(tr); h != nil {
		return nil, h.released, nil
	}
	for _, r := range s.regions {
		if !r.timeRange.OverlapsWith(tr) {
			continue
		}
		if r.pending != nil {
			return nil, r.pending, nil
		}
		return nil, nil, heldBy(r, tr, false)
	}
	h := &hold{timeRange: tr, released: make(chan struct{})}
	s.holds = append(s.holds, h)
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.holds = slices.DeleteFunc(s.holds, func(o *hold) bool { return o == h })
		close(h.released)
	}, nil, nil
}

// holdAt returns a hold that tr reaches, or nil when there is none. The caller must
// hold s.mu.
func (s *Set[R]) holdAt(tr telem.TimeRange) *hold {
	for _, h := range s.holds {
		if h.timeRange.OverlapsWith(tr) {
			return h
		}
	}
	return nil
}

// ResourceAt returns the resource of a region that tr reaches, preferring a bounded
// region, and false when there is none. Unless a bounded region reaches tr, it first
// waits for each hold and each region that is opening or closing on tr, so a caller
// must not hold a lock that the holder, the opener, or the closer needs. The caller
// holds no claim on the resource, so it may read only state that is safe to read
// without one.
func (s *Set[R]) ResourceAt(tr telem.TimeRange) (R, bool) {
	for {
		res, ok, wait := s.resourceAt(tr)
		if wait == nil {
			return res, ok
		}
		<-wait
	}
}

func (s *Set[R]) resourceAt(
	tr telem.TimeRange,
) (res R, ok bool, wait <-chan struct{}) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if h := s.holdAt(tr); h != nil {
		wait = h.released
	}
	for _, r := range s.regions {
		if !r.timeRange.OverlapsWith(tr) {
			continue
		}
		if r.pending != nil {
			wait = r.pending
			continue
		}
		res, ok = r.resource, true
		if r.bounded {
			return res, ok, nil
		}
	}
	return res, ok, wait
}

// Resource returns the resource of the claim's region. Only Use may change it.
func (c *Claim[R]) Resource() R { return c.region.resource }

// Use calls f with the resource of the claim's region and returns its error. Calls to f
// are serialized across the claims of the region. f must not call Use on a claim of the
// same region.
func (c *Claim[R]) Use(f func(R) error) error {
	c.region.use.Lock()
	defer c.region.use.Unlock()
	return f(c.region.resource)
}

// MoveStart moves the start of the claim's region to start, which frees any time before
// it, also from a claim that joins the region later. It returns an error that wraps
// ErrHeld and validate.ErrValidation when the region would reach another region or a
// hold. A bounded region only moves back, and a start at or after the end of the region
// does nothing.
func (c *Claim[R]) MoveStart(start telem.TimeStamp) error {
	s := c.region.set
	s.mu.Lock()
	defer s.mu.Unlock()
	r := c.region
	if start.Before(r.timeRange.Start) {
		if err := s.resize(r, start.Range(r.timeRange.End)); err != nil {
			return err
		}
		r.placed = true
		return nil
	}
	if !r.bounded && start.Before(r.timeRange.End) {
		r.timeRange.Start = start
		r.placed = true
	}
	return nil
}

// Reach moves the end of the claim's region forward to end. It does nothing when the
// region already reaches end. It returns an error that wraps ErrHeld and
// validate.ErrValidation when the region would reach another region or a hold.
func (c *Claim[R]) Reach(end telem.TimeStamp) error {
	s := c.region.set
	s.mu.Lock()
	defer s.mu.Unlock()
	if !end.After(c.region.timeRange.End) {
		return nil
	}
	return s.resize(c.region, c.region.timeRange.Start.Range(end))
}

// resize sets the time range of r to grown. The caller must hold s.mu.
func (s *Set[R]) resize(r *region[R], grown telem.TimeRange) error {
	if h := s.holdAt(grown); h != nil {
		return NewHeldError(h.timeRange, grown, nil, true)
	}
	for _, o := range s.regions {
		if o == r || (o.bounded && !r.bounded) {
			continue
		}
		if o.timeRange.OverlapsWith(grown) {
			return heldBy(o, grown, true)
		}
	}
	r.timeRange = grown
	return nil
}

// Release releases the claim, which the caller must do once. When the claim is the last
// of its region, Release calls closeLast with the resource of the region and returns
// its error: a Set closes no resource itself. closeLast runs with no lock held, and may
// grow the region with Reach on the claim. Until closeLast returns, opens, holds, and
// ResourceAt on the time range of the region wait, as they wait for a region that is
// opening.
func (c *Claim[R]) Release(closeLast func(R) error) error {
	r := c.region
	r.set.mu.Lock()
	r.claims.Remove(c)
	last := len(r.claims) == 0
	if last {
		r.pending = make(chan struct{})
	}
	r.set.mu.Unlock()
	if !last {
		return nil
	}
	defer func() {
		r.set.mu.Lock()
		defer r.set.mu.Unlock()
		r.set.remove(r)
		r.wake()
	}()
	return closeLast(r.resource)
}
