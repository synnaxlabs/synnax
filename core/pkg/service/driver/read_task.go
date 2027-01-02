// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package driver

import (
	"context"
	"sync"
	"time"
	"uuid"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/breaker"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/signal"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
)

// Source opens the reads of a ReadTask.
type Source interface {
	// Open acquires what the reads of one run need and returns the Reader that owns it.
	// Its error answers the start command.
	Open(ctx context.Context) (Reader, error)
}

// Batch is one result of Reader.Read.
type Batch struct {
	// Frame holds the samples to write.
	Frame framer.Frame
	// EndDomains holds clocks of the time groups of the task. The task ends their
	// domains after it writes Frame, which frees the time before their next samples for
	// a writer in persist mode.
	EndDomains channel.Keys
}

// Empty returns true if the batch holds nothing for the task to do.
func (b Batch) Empty() bool { return b.Frame.Empty() && len(b.EndDomains) == 0 }

// Reader produces the batches of one run of a ReadTask.
type Reader interface {
	// Start gives the reader the clock that storage picked for each channel in the time
	// groups of the task. A frame holds the times of a group under its clock. The task
	// calls Start once, before the first Read, and not when its writer fails to open.
	Start(clocks framer.PickedClocks)
	// Read blocks until the next batch is ready or ctx is cancelled. An empty batch
	// with a nil error writes nothing and reports the source as healthy. An error
	// that matches ErrTemporary makes the task warn, back off, and call Read again.
	// An error that matches ErrDegraded makes the task warn and write the batch that
	// came with it. Any other error stops the task.
	Read(ctx context.Context) (Batch, error)
	// Close releases what Open acquired. The task calls it after the last Read returns.
	Close() error
}

// ReadTaskConfig is the configuration for a ReadTask.
type ReadTaskConfig struct {
	// Source produces the frames to write.
	//
	// [REQUIRED]
	Source Source
	// DB opens the transactions that status writes run in.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Status writes the statuses of the task.
	//
	// [REQUIRED]
	Status *status.Service
	// Framer opens the writer of the task.
	//
	// [REQUIRED]
	Framer *framer.Service
	// Channel names the channels in the errors that the statuses of the task show.
	//
	// [REQUIRED]
	Channel *channel.Service
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL]
	alamos.Instrumentation
	// Channels are the keys of every channel the source writes to.
	//
	// [REQUIRED]
	Channels channel.Keys
	// TimeGroups holds the stored channels in Channels. The channels of one group take
	// their times together, and a frame holds all of them or none.
	//
	// [OPTIONAL]
	TimeGroups []channel.Keys
	// Task is the stored task this instance runs.
	//
	// [REQUIRED]
	Task task.Task
	// Scaler holds the scales that Source applies. The task shows its warning, and
	// resets it at each start.
	//
	// [OPTIONAL]
	Scaler *scale.Scaler
	// Note returns a fact about Source that needs no action, or an empty string. The
	// task calls it after each read, and shows it in its status while it runs well.
	//
	// [OPTIONAL]
	Note func() string
	// Breaker sets the backoff between reads that fail with ErrTemporary.
	//
	// [OPTIONAL] - Defaults to retrying forever, from 1s up to 30s between reads.
	Breaker breaker.Config
	// Mode selects whether the writer persists, streams, or does both.
	//
	// [OPTIONAL] - Defaults to persisting and streaming.
	Mode framer.WriterMode
}

var (
	_ config.Config[ReadTaskConfig] = ReadTaskConfig{}
	// DefaultReadTaskConfig is the default configuration for a ReadTask.
	DefaultReadTaskConfig = ReadTaskConfig{
		Breaker: breaker.Config{
			BaseInterval: time.Second,
			Scale:        2,
			MaxInterval:  30 * time.Second,
			MaxRetries:   breaker.InfiniteRetries,
			Clock:        xtime.Real,
		},
	}
)

// Override implements config.Config.
func (c ReadTaskConfig) Override(other ReadTaskConfig) ReadTaskConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.Source = override.Nil(c.Source, other.Source)
	c.DB = override.Nil(c.DB, other.DB)
	c.Status = override.Nil(c.Status, other.Status)
	c.Framer = override.Nil(c.Framer, other.Framer)
	c.Channel = override.Nil(c.Channel, other.Channel)
	c.Channels = override.Slice(c.Channels, other.Channels)
	c.TimeGroups = override.Slice(c.TimeGroups, other.TimeGroups)
	if other.Task.Key != uuid.Nil() {
		c.Task = other.Task
	}
	c.Scaler = override.Nil(c.Scaler, other.Scaler)
	c.Note = override.Nil(c.Note, other.Note)
	c.Breaker = c.Breaker.Override(other.Breaker)
	c.Mode = override.Numeric(c.Mode, other.Mode)
	return c
}

// Validate implements config.Config.
func (c ReadTaskConfig) Validate() error {
	v := validate.New()
	v.NotNil("source", c.Source)
	v.NotNil("db", c.DB)
	v.NotNil("status", c.Status)
	v.NotNil("framer", c.Framer)
	v.NotEmptySlice("channels", c.Channels)
	v.Ternary("task", c.Task.Key == uuid.Nil(), "must have a key")
	v.Exec(c.Breaker.Validate)
	return v.Error()
}

// ReadTask runs a Source and writes its frames to the Core. It handles the start and
// stop commands, opens its writer when it starts, and reports the health of the source
// through the task status. A failed write stops the task, also while the source waits
// for its next frame. Safe for concurrent use.
type ReadTask struct {
	*Runner
	cfg ReadTaskConfig
	// endRun ends the reads of the current run. open sets it, and a stop never calls it
	// during open.
	endRun func()
}

var _ Task = (*ReadTask)(nil)

// NewReadTask validates the configuration and returns a stopped ReadTask.
func NewReadTask(cfgs ...ReadTaskConfig) (*ReadTask, error) {
	cfg, err := config.New(DefaultReadTaskConfig, cfgs...)
	if err != nil {
		return nil, err
	}
	t := &ReadTask{cfg: cfg}
	t.Runner, err = NewRunner(RunnerConfig{
		DB:              cfg.DB,
		Status:          cfg.Status,
		Channel:         cfg.Channel,
		Instrumentation: cfg.Instrumentation,
		Task:            cfg.Task,
		Open:            t.open,
		EndRun:          func() { t.endRun() },
	})
	if err != nil {
		return nil, err
	}
	return t, nil
}

func (t *ReadTask) open(ctx context.Context) (func(context.Context) error, error) {
	r, err := t.cfg.Source.Open(ctx)
	if err != nil {
		return nil, err
	}
	if t.cfg.Scaler != nil {
		t.cfg.Scaler.Reset()
	}
	ending := make(chan struct{})
	t.endRun = func() { close(ending) }
	return func(ctx context.Context) error { return t.run(ctx, r, ending) }, nil
}

// errWriterClosed is the error of a run whose writer stops before the run does.
var errWriterClosed = errors.New("writer closed unexpectedly")

// run reads frames from r and writes them until ending closes, ctx ends, or a read or a
// write fails. When ending closes, the writer still writes the last frame and commits.
func (t *ReadTask) run(
	ctx context.Context,
	r Reader,
	ending <-chan struct{},
) (err error) {
	// A failed write cancels readCtx, so that a source that waits for its next frame
	// does not hide the failure. A stop cancels it too, and leaves ctx live for the
	// writer.
	readCtx, fail := context.WithCancelCause(ctx)
	var (
		w  *frameWriter
		wg sync.WaitGroup
	)
	wg.Go(func() {
		select {
		case <-ending:
			fail(errRunStopped)
		case <-readCtx.Done():
		}
	})
	defer func() {
		fail(nil)
		wg.Wait()
		if w != nil {
			err = errors.Combine(w.close(), err)
		}
		err = errors.Combine(err, r.Close())
	}()
	// stopped returns the error of a run whose reads are cancelled: nil for a stop.
	stopped := func() error {
		select {
		case <-ctx.Done():
			return nil
		case <-ending:
			return nil
		default:
			return context.Cause(readCtx)
		}
	}
	if w, err = t.openWriter(ctx, fail); err != nil {
		return err
	}
	return t.copy(readCtx, r, w, stopped)
}

// copy writes each frame of r to w until ctx ends or a read or a write fails. stopped
// returns the result of a run whose ctx ended.
func (t *ReadTask) copy(
	ctx context.Context,
	r Reader,
	w *frameWriter,
	stopped func() error,
) error {
	brk, err := breaker.NewBreaker(t.cfg.Breaker)
	if err != nil {
		return err
	}
	r.Start(w.clocks)
	t.showScaling(ctx)
	for {
		b, err := r.Read(ctx)
		if b.Empty() && ctx.Err() != nil {
			return stopped()
		}
		if errors.Is(err, ErrTemporary) {
			t.Report(ctx, "Failed to read data", err)
			if !brk.Wait(ctx) {
				if ctx.Err() != nil {
					return stopped()
				}
				return err
			}
			continue
		}
		if err != nil && !errors.Is(err, ErrDegraded) {
			return err
		}
		brk.Reset()
		t.Report(ctx, "Failed to read some data", err)
		t.showScaling(ctx)
		if t.cfg.Note != nil {
			t.ShowNote(ctx, t.cfg.Note())
		}
		if !w.write(b) {
			return stopped()
		}
	}
}

func (t *ReadTask) showScaling(ctx context.Context) {
	if t.cfg.Scaler != nil {
		t.ShowScaling(ctx, t.cfg.Scaler)
	}
}

// frameWriter streams the frames of one run to the Core.
type frameWriter struct {
	// clocks holds the clock that storage picked for each channel of the time groups.
	clocks   framer.PickedClocks
	requests confluence.Inlet[framer.WriterRequest]
	sCtx     signal.Context
	cancel   context.CancelFunc
}

// openWriter opens a writer that calls fail with its first error. The writer runs until
// it closes. When ctx ends first, it drops the frames that it has not written.
func (t *ReadTask) openWriter(
	ctx context.Context,
	fail context.CancelCauseFunc,
) (*frameWriter, error) {
	units, unitKeys := task.UnitsOf(t.cfg.Task, t.cfg.Channels)
	sw, opened, err := t.cfg.Framer.NewTimedStreamWriter(ctx, framer.WriterConfig{
		ControlSubject: control.Subject{
			Name:   t.cfg.Task.Name,
			Source: framer.SubjectReference(t.cfg.Task.ResourceID()),
		},
		Keys:              t.cfg.Channels,
		TimeGroups:        t.cfg.TimeGroups,
		Units:             units,
		UnitKeys:          unitKeys,
		Mode:              t.cfg.Mode,
		ErrOnUnauthorized: new(true),
	})
	if err != nil {
		return nil, err
	}
	var (
		requests  = confluence.NewStream[framer.WriterRequest]()
		responses = confluence.NewStream[framer.WriterResponse]()
	)
	sw.InFrom(requests)
	sw.OutTo(responses)
	sCtx, cancel := signal.WithCancel(
		ctx,
		signal.WithInstrumentation(t.cfg.Instrumentation),
	)
	sw.Flow(
		sCtx, confluence.CloseOutputInletsOnExit(), confluence.RecoverWithErrOnPanic(),
	)
	sCtx.Go(func(context.Context) error {
		for res := range responses.Outlet() {
			if res.Err != nil {
				fail(res.Err)
			}
		}
		fail(errWriterClosed)
		return nil
	}, signal.RecoverWithErrOnPanic())
	return &frameWriter{
		clocks:   opened.Clocks,
		requests: requests,
		sCtx:     sCtx,
		cancel:   cancel,
	}, nil
}

// write sends b to the writer, also during a stop, so that a stop drops no frame that
// the source returned. It returns false when the writer has stopped.
func (w *frameWriter) write(b Batch) bool {
	if !b.Frame.Empty() && !w.send(framer.WriterRequest{
		Command: framer.WriterCommandWrite,
		Frame:   b.Frame,
	}) {
		return false
	}
	return len(b.EndDomains) == 0 || w.send(framer.WriterRequest{
		Command: framer.WriterCommandEndDomain,
		Config:  framer.WriterConfig{Keys: b.EndDomains},
	})
}

func (w *frameWriter) send(req framer.WriterRequest) bool {
	select {
	case w.requests.Inlet() <- req:
		return true
	case <-w.sCtx.Stopped():
		return false
	}
}

// close commits the written frames and returns the first error of the writer.
func (w *frameWriter) close() error {
	defer w.cancel()
	w.requests.Close()
	return w.sCtx.Wait()
}
