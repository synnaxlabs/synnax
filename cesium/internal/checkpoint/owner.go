// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package checkpoint

import (
	"context"
	"sync"

	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/validate"
)

// ErrDiskFull is the error that Prepare reports when the root holds 16 logs below the
// next log.
var ErrDiskFull = errors.New("disk full")

// ErrCleanFailed marks the error that OnFailed gets when the removal of the heads and
// logs that a switch no longer needs fails.
var ErrCleanFailed = errors.New("failed to remove the files that no data needs")

// maxLogs is the most logs that the root keeps while heads fail.
const maxLogs = 16

// Config is the configuration of an owner.
type Config struct {
	// FS is the root of the database.
	//
	// [REQUIRED]
	FS xfs.FS
	// DB is the identity of the database.
	//
	// [OPTIONAL]
	DB uint64
	// LogSize is the size of each new log file.
	//
	// [REQUIRED]
	LogSize int64
	// OnPrepared reports that the file of a log is ready, or why it is not.
	//
	// [REQUIRED]
	OnPrepared func(next uint64, err error)
	// OnFailed gets the generation of each head that fails, and an error that names the
	// failed step: the write of the head, or the removal of the heads and logs that the
	// switch no longer needs, which ErrCleanFailed marks. After a failed removal the
	// head stands, and the next switch tries the removal again. It runs on the step of
	// the owner or as Run returns, and must return at once.
	//
	// [REQUIRED]
	OnFailed func(generation uint64, err error)
	// Executor runs each step of the owner. It must run every function it gets.
	//
	// [REQUIRED]
	Executor func(f func())
}

// validate returns an error that wraps validate.ErrValidation when a field of c is not
// set.
func (c Config) validate() error {
	v := validate.New("checkpoint.Config")
	v.NotNil("fs", c.FS)
	v.Positive("log_size", c.LogSize)
	v.NotNil("on_prepared", c.OnPrepared)
	v.NotNil("on_failed", c.OnFailed)
	v.NotNil("executor", c.Executor)
	return v.Error()
}

// Owner owns the heads and log files. It makes the file of the next log when the log
// asks, and writes the head of a log when the state hands it the snapshot of the
// switch, then removes what the switch no longer needs. Each step runs on its executor,
// and its calls return at once. An Owner is safe for concurrent use.
type Owner struct {
	cfg  Config
	wake chan struct{}
	exit chan struct{}
	mu   struct {
		sync.Mutex
		prepare []uint64
		heads   []head
		closed  bool
	}
	stepped chan bool
}

// New returns an owner of cfg.
func New(cfg Config) (*Owner, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return &Owner{
		cfg:     cfg,
		wake:    make(chan struct{}, 1),
		exit:    make(chan struct{}),
		stepped: make(chan bool, 1),
	}, nil
}

func (o *Owner) signal() {
	select {
	case o.wake <- struct{}{}:
	default:
	}
}

// Prepare queues the file of the log of generation next and the removal of a leftover
// head of that generation. It reports the result to OnPrepared: an error that wraps
// ErrDiskFull when the root holds maxLogs logs below next.
func (o *Owner) Prepare(next uint64) {
	o.mu.Lock()
	o.mu.prepare = append(o.mu.prepare, next)
	o.mu.Unlock()
	o.signal()
}

type head struct {
	generation uint64
	snapshot   *state.Snapshot
}

// Head queues the head of the log of generation and then the removal of the heads and
// logs that the switch no longer needs. The head holds s, the durable state at the
// switch. A failed head leaves the older head and its logs in place, and goes to
// OnFailed.
func (o *Owner) Head(generation uint64, s *state.Snapshot) {
	o.mu.Lock()
	o.mu.heads = append(o.mu.heads, head{generation: generation, snapshot: s})
	o.mu.Unlock()
	o.signal()
}

// Run runs one step of the owner each time work is queued, until Close or until ctx is
// done. It returns the error of ctx, or nil at Close. When ctx ends, Run reports each
// queued log file to OnPrepared and each queued head to OnFailed, with the error of
// ctx.
func (o *Owner) Run(ctx context.Context) error {
	defer close(o.exit)
	for {
		if err := ctx.Err(); err != nil {
			o.drop(err)
			return err
		}
		select {
		case <-ctx.Done():
			continue
		case <-o.wake:
		}
		o.cfg.Executor(o.run)
		if <-o.stepped {
			return nil
		}
	}
}

// drop takes the queued work out of o and reports each item to its hook with err.
func (o *Owner) drop(err error) {
	o.mu.Lock()
	prepare, heads := o.mu.prepare, o.mu.heads
	o.mu.prepare, o.mu.heads = nil, nil
	o.mu.Unlock()
	for _, next := range prepare {
		o.cfg.OnPrepared(next, err)
	}
	for _, h := range heads {
		o.cfg.OnFailed(h.generation, errors.Wrapf(err, writeFailed, h.generation))
	}
}

// run is one step: it prepares each queued log, then writes each queued head.
func (o *Owner) run() {
	o.mu.Lock()
	prepare, heads, closed := o.mu.prepare, o.mu.heads, o.mu.closed
	o.mu.prepare, o.mu.heads = nil, nil
	o.mu.Unlock()
	for _, next := range prepare {
		o.cfg.OnPrepared(next, o.prepare(next))
	}
	for _, h := range heads {
		if err := o.write(h); err != nil {
			o.cfg.OnFailed(h.generation, err)
		}
	}
	o.stepped <- closed
}

const writeFailed = "failed to write the head of log %d"

// write writes the head h, then cleans the root. Its error names the step that failed.
func (o *Owner) write(h head) error {
	if err := Write(o.cfg.FS, o.cfg.DB, h.generation, h.snapshot); err != nil {
		return errors.Wrapf(err, writeFailed, h.generation)
	}
	if err := Clean(o.cfg.FS, h.generation); err != nil {
		return errors.Mark(errors.Wrapf(
			err,
			"failed to remove the heads and logs that log %d no longer needs",
			h.generation,
		), ErrCleanFailed)
	}
	return nil
}

// prepare makes the file of the log of generation next, unless the root holds maxLogs
// logs below next. Only a head removes logs.
func (o *Owner) prepare(next uint64) error {
	n, err := countLogs(o.cfg.FS, next)
	if err != nil {
		return err
	}
	if n >= maxLogs {
		return errors.Wrapf(ErrDiskFull, "%d logs since the oldest head", n)
	}
	return prepareLog(o.cfg.FS, next, o.cfg.LogSize)
}

// countLogs returns the number of logs in fs below generation below.
func countLogs(fs xfs.FS, below uint64) (int, error) {
	entries, err := fs.List("")
	if err != nil {
		return 0, err
	}
	var n int
	for _, e := range entries {
		if g, ok := generationOf(e.Name(), ".log"); ok && g < below {
			n++
		}
	}
	return n, nil
}

// Close stops the owner after its queued work and waits for Run to return.
func (o *Owner) Close() {
	o.mu.Lock()
	o.mu.closed = true
	o.mu.Unlock()
	o.signal()
	<-o.exit
}
