// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package update holds what a Core knows about the updates of its standalone Drivers.
package update

import (
	"sync"

	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// maxCheckAge is how long a Driver may send no update check before the Core takes it as
// out of reach.
const maxCheckAge = 30 * telem.Second

// Service holds the last check of each Driver and the update that a person requested,
// in memory only. It is safe for concurrent use.
type Service struct {
	// version is the Driver release that this Core serves, or nil when it has none.
	version *string
	now     func() telem.TimeStamp
	opened  telem.TimeStamp
	mu      struct {
		sync.Mutex
		racks map[rack.Key]*state
	}
}

type state struct {
	check     Check
	checked   telem.TimeStamp
	requested *Request
	// stopping is true once the Driver has the word to stop its tasks for requested.
	stopping bool
	ended    *Ended
}

// New returns a Service for a Core that serves the Driver release called driver. A
// development version means that the Core has no release.
func New(driver string, now func() telem.TimeStamp) *Service {
	s := &Service{now: now, opened: now()}
	if !version.IsDev(driver) {
		s.version = &driver
	}
	s.mu.racks = make(map[rack.Key]*state)
	return s
}

// Check records a check of the Driver of a rack, and returns the answer to it.
func (s *Service) Check(key rack.Key, check Check) Answer {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.mu.racks[key]
	if !ok {
		r = &state{}
		s.mu.racks[key] = r
	}
	now := s.now()
	r.expire(now)
	r.advance(check)
	r.check, r.checked = check, now
	return Answer{Version: s.version, Request: r.requested}
}

// Request asks the Driver of a rack to update. It returns an error wrapping
// validate.ErrValidation when the Driver cannot do so now.
func (s *Service) Request(key rack.Key, req Request) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	r, ok := s.mu.racks[key]
	if !ok || r.checked.Span(now) > maxCheckAge {
		return errors.Wrap(
			validate.ErrValidation,
			"the Driver does not check for updates",
		)
	}
	r.expire(now)
	if r.requested != nil {
		return errors.Wrapf(
			validate.ErrValidation,
			"the Driver already updates to %s",
			r.requested.Version,
		)
	}
	if !r.check.Updatable {
		return errors.Wrap(validate.ErrValidation, "the Driver cannot update itself")
	}
	if req.Version != r.check.Version &&
		(s.version == nil || req.Version != *s.version) {
		return errors.Wrapf(
			validate.ErrValidation,
			"this Core does not have the Driver release %s",
			req.Version,
		)
	}
	r.requested, r.stopping, r.ended = &req, false, nil
	return nil
}

// Retrieve returns what the Core knows about the update of the Driver of a rack.
func (s *Service) Retrieve(key rack.Key) State {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	state := State{Version: s.version}
	r, ok := s.mu.racks[key]
	if !ok {
		state.Waiting = s.opened.Span(now) <= maxCheckAge
		return state
	}
	r.expire(now)
	if r.checked.Span(now) <= maxCheckAge {
		state.Check = new(r.check)
	}
	state.Requested, state.Ended = r.requested, r.ended
	return state
}

// expire ends a request that the Driver did not start to act on in time, so it never
// stops tasks long after a person confirmed.
func (r *state) expire(now telem.TimeStamp) {
	if r.requested == nil || r.stopping || r.checked.Span(now) <= maxCheckAge {
		return
	}
	r.end(&Failure{
		Message: "Lost the Driver before the update",
		Description: "The Driver did not answer for 30 seconds, so the Core dropped " +
			"the update. No task was stopped. Update again when the Driver is connected.",
	})
}

// advance applies a new check of the Driver to the request, if any.
func (r *state) advance(check Check) {
	if r.requested == nil {
		return
	}
	if check.Instance != r.check.Instance {
		// Each new instance ends the request. If not, a Driver that comes back on its
		// old version stops its tasks again and again.
		r.endAt(check.Version)
		return
	}
	if check.Request == nil || *check.Request != r.requested.Key {
		return
	}
	if check.Failure != nil {
		r.end(check.Failure)
	} else if check.Stopping {
		r.stopping = true
	}
}

// endAt ends the request with the version that the Driver came back with.
func (r *state) endAt(version string) {
	if version == r.requested.Version {
		r.end(nil)
		return
	}
	r.end(&Failure{
		Message: "Driver came back with version " + version,
		Description: "The update to " + r.requested.Version + " did not take effect. " +
			"Read the log of the Driver for the cause.",
	})
}

func (r *state) end(failure *Failure) {
	r.ended = &Ended{Request: *r.requested, Failure: failure}
	r.requested, r.stopping = nil, false
}
