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
	"uuid"

	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// maxCheckAge is how long a Driver may send no update check before the Core takes it as
// out of reach.
const maxCheckAge = 30 * telem.Second

// Service holds the last check of each Driver and the update that a person requested,
// in
// memory only. It is safe for concurrent use.
type Service struct {
	// version is the Driver release that this Core serves.
	version string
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

// New returns a Service for a Core that serves the Driver release version.
func New(version string, now func() telem.TimeStamp) *Service {
	s := &Service{version: version, now: now, opened: now()}
	s.mu.racks = make(map[rack.Key]*state)
	return s
}

// Check records a check of the Driver of a rack, and returns the update that it must
// do.
func (s *Service) Check(key rack.Key, check Check) *Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.mu.racks[key]
	if !ok {
		r = &state{}
		s.mu.racks[key] = r
	}
	now := s.now()
	r.expire(now)
	if r.requested != nil {
		if check.Instance != r.check.Instance {
			// Each new instance ends the request. If not, a Driver that comes back on
			// its
			// old version stops its tasks again and again.
			r.endAt(check.Version)
		} else if check.Request == r.requested.Key {
			if check.Error != nil {
				r.end(check.Error)
			} else if check.Stage == StageStopping {
				r.stopping = true
			}
		}
	}
	r.check, r.checked = check, now
	return r.requested
}

// Request asks the Driver of a rack to update. It returns an error wrapping
// validate.ErrValidation when the Driver cannot do so now.
func (s *Service) Request(key rack.Key, req Request) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	r, ok := s.mu.racks[key]
	if !ok || r.checked.Span(now) > maxCheckAge {
		return errors.Wrapf(validate.ErrValidation, "the Driver is not connected")
	}
	r.expire(now)
	if r.requested != nil {
		return errors.Wrapf(
			validate.ErrValidation,
			"the Driver already updates to %s",
			r.requested.Version,
		)
	}
	if !r.check.CanUpdate {
		return errors.Wrapf(validate.ErrValidation, "the Driver cannot update itself")
	}
	if req.Version != s.version && req.Version != r.check.Version {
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
	check := r.check
	state.Check, state.Checked = &check, r.checked
	state.Requested, state.Ended = r.requested, r.ended
	return state
}

// expire ends a request that the Driver did not start to act on in time, so it never
// stops tasks long after a person confirmed.
func (r *state) expire(now telem.TimeStamp) {
	if r.requested == nil || r.stopping || r.checked.Span(now) <= maxCheckAge {
		return
	}
	r.end(&Error{
		Message: "Lost the Driver before the update",
		Description: "The Driver did not answer for 30 seconds, so the Core dropped " +
			"the update. No task was stopped. Update again when the Driver is connected.",
	})
}

// endAt ends the request with the version that the Driver came back with.
func (r *state) endAt(version string) {
	if version == r.requested.Version {
		r.end(nil)
		return
	}
	r.end(&Error{
		Message: "Driver came back with version " + version,
		Description: "The update to " + r.requested.Version + " did not take effect. " +
			"Read the log of the Driver for the cause.",
	})
}

func (r *state) end(err *Error) {
	r.ended = &Ended{Request: *r.requested, Error: err}
	r.requested, r.stopping = nil, false
}

// Stage is how far a Driver is with a requested update.
type Stage string

const (
	// StageDownloading is when the Driver gets and checks the new file.
	StageDownloading Stage = "downloading"
	// StageStopping is when the Driver stops its tasks to restart.
	StageStopping Stage = "stopping"
)

// Error says why an update failed.
type Error struct {
	Message     string `json:"message"     msgpack:"message"`
	Description string `json:"description" msgpack:"description"`
}

// Check is what a Driver tells its Core every few seconds. A Driver of the last or
// the next minor sends it too, so its shape must stay readable across minors.
type Check struct {
	// Version is the version of the Driver.
	Version string `json:"version" msgpack:"version"`
	// Platform is the platform in the name of the Driver's release file.
	Platform string `json:"platform" msgpack:"platform"`
	// Instance is a new key for each start of the Driver.
	Instance uuid.UUID `json:"instance" msgpack:"instance"`
	// CanUpdate is false when no service can restart the Driver.
	CanUpdate bool `json:"can_update" msgpack:"can_update"`
	// Request is the key of the request that Stage and Error are about.
	Request uuid.UUID `json:"request" msgpack:"request"`
	// Stage is how far the Driver is. It is empty when the Driver does not update.
	Stage Stage `json:"stage,omitempty" msgpack:"stage,omitempty"`
	// Error is why the update failed.
	Error *Error `json:"error,omitempty" msgpack:"error,omitempty"`
}

// Request is an update that a person confirmed.
type Request struct {
	Key uuid.UUID `json:"key" msgpack:"key"`
	// Version is the release to start. The version that the Driver has restarts it.
	Version string `json:"version" msgpack:"version"`
	// Tasks are the tasks that the person saw running, and agreed to stop.
	Tasks []task.Key `json:"tasks" msgpack:"tasks"`
}

// Ended is the last request that ended. Error is nil when it succeeded.
type Ended struct {
	Request Request `json:"request"         msgpack:"request"`
	Error   *Error  `json:"error,omitempty" msgpack:"error,omitempty"`
}

// State is what the Core knows about the update of a Driver.
type State struct {
	// Version is the Driver release that the Core serves.
	Version string `json:"version" msgpack:"version"`
	// Waiting is true just after the Core started, while the Driver may still connect.
	Waiting bool `json:"waiting" msgpack:"waiting"`
	// Check is the last check of the Driver. It is nil when the Driver sent none.
	Check     *Check          `json:"check,omitempty"     msgpack:"check,omitempty"`
	Checked   telem.TimeStamp `json:"checked"             msgpack:"checked"`
	Requested *Request        `json:"requested,omitempty" msgpack:"requested,omitempty"`
	Ended     *Ended          `json:"ended,omitempty"     msgpack:"ended,omitempty"`
}
