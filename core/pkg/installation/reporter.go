// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package installation

import (
	"slices"
	"sync"
	"time"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/telem"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// ReporterConfig is the configuration of a Reporter.
type ReporterConfig struct {
	// Instrumentation logs each write that fails.
	//
	// [OPTIONAL] - Defaults to noop instrumentation.
	alamos.Instrumentation
	// Dir is the state folder. The Reporter creates it, and sets its access.
	//
	// [OPTIONAL] - Empty for a Reporter that keeps the state in memory only.
	Dir string
	// Version is the version of the Core.
	//
	// [REQUIRED]
	Version string
	// Data is the absolute path of the folder that holds the data of the Core.
	//
	// [OPTIONAL] - Empty when the Core has no such folder, or cannot tell.
	Data string
	// Settings are the settings that the Core read from its config file.
	//
	// [OPTIONAL] - Nil when the Core cannot read them.
	Settings *Settings
	// ConsoleUpdates is whether an administrator can update the Core from the Console.
	//
	// [OPTIONAL] - Defaults to false.
	ConsoleUpdates *bool
	// Interval is the least time between two writes.
	//
	// [OPTIONAL] - Defaults to 1 second.
	Interval time.Duration
	// Clock stamps each state and paces the writes.
	//
	// [OPTIONAL] - Defaults to xtime.Real.
	Clock xtime.Clock
}

var _ config.Config[ReporterConfig] = ReporterConfig{}

// Override implements config.Config.
func (c ReporterConfig) Override(other ReporterConfig) ReporterConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.Dir = override.String(c.Dir, other.Dir)
	c.Version = override.String(c.Version, other.Version)
	c.Data = override.String(c.Data, other.Data)
	c.Settings = override.Nil(c.Settings, other.Settings)
	c.ConsoleUpdates = override.Nil(c.ConsoleUpdates, other.ConsoleUpdates)
	c.Interval = override.Numeric(c.Interval, other.Interval)
	c.Clock = override.Nil(c.Clock, other.Clock)
	return c
}

// Validate implements config.Config.
func (c ReporterConfig) Validate() error {
	v := validate.New()
	v.NotEmptyString("version", c.Version)
	v.NotNil("console_updates", c.ConsoleUpdates)
	v.Positive("interval", c.Interval)
	v.NotNil("clock", c.Clock)
	return v.Error()
}

// Reporter writes the state of the Core that this process runs to core.json. Its
// methods other than Close return before the write, so they never hold up the Core. A
// write that fails logs a warning, and the Reporter tries again after the interval.
// Reporter is safe for concurrent use. A nil Reporter reports nothing.
type Reporter struct {
	cfg ReporterConfig
	// writing orders the writes. A caller that needs both locks takes it before mu.
	writing struct {
		sync.Mutex
		// secured is whether the state folder has its owner and its access.
		secured bool
		// failing is whether the last write failed. Only the first failure logs.
		failing bool
	}
	mu struct {
		sync.Mutex
		state State
		// idle is since when a stop of the Core interrupts nothing. It is zero while
		// a stop does, and before the first call of Activities.
		idle time.Time
		// next is the time of the earliest next write.
		next time.Time
		// due writes the state at next. It is nil when the file holds the state.
		due    xtime.Timer
		closed bool
	}
}

// OpenReporter returns a Reporter for this process, and writes that the Core starts.
// The state keeps the cause in core.json until the Core serves, so that a Core that
// fails again and again always shows why. It also keeps the use of the disk and the
// first setup, until the Core reports them again. The caller must call Close.
func OpenReporter(cfgs ...ReporterConfig) (*Reporter, error) {
	cfg, err := config.New(
		ReporterConfig{
			ConsoleUpdates: new(false),
			Interval:       time.Second,
			Clock:          xtime.Real,
		},
		cfgs...,
	)
	if err != nil {
		return nil, err
	}
	id, started, err := thisProcess()
	if err != nil {
		return nil, err
	}
	r := &Reporter{cfg: cfg}
	r.mu.state = State{
		Version:        cfg.Version,
		Data:           cfg.Data,
		Settings:       cfg.Settings,
		ConsoleUpdates: *cfg.ConsoleUpdates,
		Phase:          PhaseStarting,
		Step:           StepConfig,
		Process:        id,
		Started:        started,
		Addresses:      []Address{},
		Activities:     []Activity{},
	}
	if cfg.Dir == "" {
		return r, nil
	}
	// A user can write to a folder that is not secure, so its cause is not the Core's.
	if err = secureDir(cfg.Dir); err == nil {
		r.writing.secured = true
		last, err := ReadState(cfg.Dir)
		if err != nil {
			cfg.L.Warn("failed to read the last state of the Core", zap.Error(err))
		} else if last != nil {
			r.mu.state.Cause = last.Cause
			if last.Data == cfg.Data {
				r.mu.state.Disk, r.mu.state.Setup = last.Disk, last.Setup
			}
		}
	}
	r.flush()
	return r, nil
}

// state returns the state of the Core now, which can be newer than the one in
// core.json.
func (r *Reporter) state() State {
	r.mu.Lock()
	defer r.mu.Unlock()
	state := r.mu.state
	state.Updated = telem.NewTimeStamp(r.cfg.Clock.Now())
	return state
}

// Step reports that the start of the Core reached step.
func (r *Reporter) Step(step Step) {
	r.update(func(s *State) { s.Step = step })
}

// Running reports that the Core serves on addresses.
func (r *Reporter) Running(addresses []Address) {
	r.update(func(s *State) {
		s.Phase = PhaseRunning
		s.Step = StepServe
		s.Addresses = addresses
		s.Cause = nil
	})
}

// Activities reports what a stop of the Core interrupts now. It writes nothing when
// that is the same as before.
func (r *Reporter) Activities(activities []Activity) {
	if r == nil {
		return
	}
	r.mu.Lock()
	same := slices.Equal(r.mu.state.Activities, activities)
	if len(activities) > 0 {
		r.mu.idle = time.Time{}
	} else if r.mu.idle.IsZero() {
		r.mu.idle = r.cfg.Clock.Now()
	}
	r.mu.Unlock()
	if !same {
		r.update(func(s *State) { s.Activities = activities })
	}
}

// DiskFull reports whether the disk of the data is full, so that the Core saves
// nothing. It writes nothing when that is the same as before.
func (r *Reporter) DiskFull(full bool) {
	if r == nil {
		return
	}
	r.mu.Lock()
	same := r.mu.state.DiskFull == full
	r.mu.Unlock()
	if !same {
		r.update(func(s *State) { s.DiskFull = full })
	}
}

// Idle returns how long a stop of the Core has interrupted nothing. It returns 0 while
// a stop does, and before the first call of Activities.
func (r *Reporter) Idle() time.Duration {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.mu.idle.IsZero() {
		return 0
	}
	return r.cfg.Clock.Now().Sub(r.mu.idle)
}

// GoBack reports how this computer can undo the last update, or that it cannot when to
// is nil.
func (r *Reporter) GoBack(to *GoBack) {
	r.update(func(s *State) { s.GoBack = to })
}

// Authority reports the certificate authority of the Core.
func (r *Reporter) Authority(ca Authority) {
	r.update(func(s *State) { s.Ca = &ca })
}

// Setup reports the first setup that is left, or that nothing is left when left is nil.
// It writes nothing when that is the same as before.
func (r *Reporter) Setup(left *Setup) {
	if r == nil {
		return
	}
	r.mu.Lock()
	last := r.mu.state.Setup
	r.mu.Unlock()
	if (last == nil) != (left == nil) || (left != nil && *last != *left) {
		r.update(func(s *State) { s.Setup = left })
	}
}

// ConsoleUpdates reports whether an administrator can update the Core from the Console.
// It writes nothing when that is the same as before.
func (r *Reporter) ConsoleUpdates(on bool) {
	if r == nil {
		return
	}
	r.mu.Lock()
	same := r.mu.state.ConsoleUpdates == on
	r.mu.Unlock()
	if !same {
		r.update(func(s *State) { s.ConsoleUpdates = on })
	}
}

// Disk reports how the disk that holds the data is used.
func (r *Reporter) Disk(disk Disk) {
	r.update(func(s *State) { s.Disk = &disk })
}

// Stopping reports that the Core stops.
func (r *Reporter) Stopping() {
	r.update(func(s *State) { s.Phase = PhaseStopping })
}

// Close writes the last state: that the Core failed with cause, or that it stopped when
// cause is nil. It returns once the file holds that state or the write failed. Calls
// after the first do nothing.
func (r *Reporter) Close(cause *Cause) {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.mu.closed {
		r.mu.Unlock()
		return
	}
	r.mu.closed = true
	if r.mu.due != nil {
		r.mu.due.Stop()
	}
	r.mu.state.Phase = PhaseStopped
	if cause != nil {
		r.mu.state.Phase = PhaseFailed
	}
	r.mu.state.Cause = cause
	r.mu.state.Addresses = []Address{}
	r.mu.state.Activities = []Activity{}
	r.mu.state.DiskFull = false
	r.mu.Unlock()
	if r.cfg.Dir == "" {
		return
	}
	r.writing.Lock()
	defer r.writing.Unlock()
	r.write(true)
}

// update changes the state with f, and makes a write due.
func (r *Reporter) update(f func(*State)) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.mu.closed {
		return
	}
	f(&r.mu.state)
	r.schedule()
}

// schedule makes a write due at the earliest time. The caller holds mu.
func (r *Reporter) schedule() {
	if r.cfg.Dir != "" && r.mu.due == nil {
		r.mu.due = r.cfg.Clock.RunAt(r.mu.next, r.flush)
	}
}

// flush writes the state, unless Close writes the last one.
func (r *Reporter) flush() {
	r.writing.Lock()
	defer r.writing.Unlock()
	r.mu.Lock()
	r.mu.due = nil
	r.mu.next = r.cfg.Clock.Now().Add(r.cfg.Interval)
	closed := r.mu.closed
	r.mu.Unlock()
	if closed || r.write(false) {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.mu.closed {
		r.schedule()
	}
}

// write writes the state, which is the last one with last, and returns whether it
// succeeded. The caller holds writing.
func (r *Reporter) write(last bool) bool {
	r.mu.Lock()
	state := r.mu.state
	r.mu.Unlock()
	state.Updated = telem.NewTimeStamp(r.cfg.Clock.Now())
	err := r.writeState(state, last)
	if err != nil && !r.writing.failing {
		r.cfg.L.Warn("failed to write the state of the Core", zap.Error(err))
	}
	r.writing.failing = err != nil
	return err == nil
}

func (r *Reporter) writeState(state State, last bool) error {
	if !r.writing.secured {
		if err := secureDir(r.cfg.Dir); err != nil {
			return err
		}
		r.writing.secured = true
	}
	err := write(r.cfg.Dir, stateFile, state)
	if err == nil || (!last && !state.DiskFull) {
		return err
	}
	// A full disk can have no space for a second file, and only these states tell the
	// person about it.
	return overwrite(r.cfg.Dir, stateFile, state)
}
