// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package signals

import (
	"context"
	"maps"
	"runtime/pprof"
	"sync"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/node"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
	"golang.org/x/sync/errgroup"
)

// feed adds the samples that one commit gives its change channels to a frame.
type feed interface {
	append(c gorp.Commit, fr framer.Frame) framer.Frame
	// records returns the Record of each channel of the feed. It runs once the channels
	// have keys.
	records() map[channel.Key]Record
}

// declare declares each of channels as a built-in channel and fills it with the stored
// channel.
func (p *Provider) declare(ctx context.Context, channels []channel.Channel) error {
	return p.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		w := p.cfg.Channel.NewWriter(tx)
		for i := range channels {
			if err := w.Declare(ctx, &channels[i]); err != nil {
				return err
			}
		}
		return nil
	})
}

// add declares channels as free, virtual, built-in channels, stores their keys in them,
// and adds f to the feeds that Run writes and its records to Records.
func (p *Provider) add(
	ctx context.Context,
	f feed,
	channels ...*channel.Channel,
) error {
	if p.started.Load() {
		return errors.New("[signals] - cannot publish a change channel after Run")
	}
	declared := make([]channel.Channel, len(channels))
	for i, ch := range channels {
		declared[i] = *ch
		declared[i].Virtual = true
		declared[i].Leaseholder = node.KeyFree
	}
	if err := p.declare(ctx, declared); err != nil {
		return err
	}
	for i, ch := range channels {
		*ch = declared[i]
		p.keys = append(p.keys, ch.Key())
	}
	p.feeds = append(p.feeds, f)
	maps.Copy(p.records, f.records())
	return nil
}

// Ready returns a channel that closes once Run has opened its writer, or has returned.
// Run opens its writer on its own goroutine, so a caller that needs the goroutines of
// the writer to exist waits on Ready.
func (p *Provider) Ready() <-chan struct{} { return p.ready }

func (p *Provider) markReady() { p.readyOnce.Do(func() { close(p.ready) }) }

// Run writes each commit of the DB to the channels that PublishTable and PublishActions
// created, as one frame, until Close or until ctx ends. The committing goroutine writes
// the frame, and waits while the writer is full. A commit before Run starts, or after
// Run returns, writes nothing. On Close, Run writes the frames it holds before it
// returns. When ctx ends first, Run drops them. Run also runs each pipeline of
// PublishFromObservable, and stops and waits for all of them before it returns. When a
// writer, its own or that of a pipeline, fails to open or stops with an error, Run
// stops and returns the error. Run only logs an error response of a writer. A second
// Run, or a
// Run after Close, returns an error.
func (p *Provider) Run(ctx context.Context) (err error) {
	defer p.markReady()
	pprof.Do(ctx, pprof.Labels("routine", "signals"), func(ctx context.Context) {
		err = p.run(ctx)
	})
	return err
}

// begin marks the Provider running, and stores stop for Close to call. When it returns
// no error, the caller must call end.
func (p *Provider) begin(stop context.CancelCauseFunc) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.mu.closed {
		return errors.New("run called after close")
	}
	if err := p.guard.Begin(); err != nil {
		return err
	}
	p.mu.stop = stop
	p.mu.running.Add(1)
	p.started.Store(true)
	return nil
}

func (p *Provider) end() {
	p.guard.End()
	p.mu.running.Done()
}

// run runs the writer on ctx, and gives it commits on a child of ctx that Close ends,
// so that the writer writes the frames it holds while ctx is live.
func (p *Provider) run(ctx context.Context) (err error) {
	commitsCtx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	if err = p.begin(stop); err != nil {
		return err
	}
	defer p.end()
	var observers errgroup.Group
	observers.Go(func() error {
		err := p.runObserved(commitsCtx)
		stop(err)
		return err
	})
	defer func() {
		stop(nil)
		err = errors.Combine(err, observers.Wait())
	}()
	if len(p.feeds) == 0 {
		p.markReady()
		<-commitsCtx.Done()
		return nil
	}
	sCtx, cancel := signal.WithCancel(
		ctx,
		signal.WithInstrumentation(p.cfg.Instrumentation),
	)
	defer cancel()
	w, err := p.openWriter(sCtx)
	if err != nil {
		return err
	}
	p.writeCommits(commitsCtx, w)
	err = sCtx.Wait()
	if ctx.Err() != nil && errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

// openWriter starts a writer on sCtx that runs until the returned changeWriter closes.
// The writer then writes the frames it holds. When sCtx ends first, it drops them.
func (p *Provider) openWriter(sCtx signal.Context) (*changeWriter, error) {
	sw, err := p.cfg.Framer.NewStreamWriter(sCtx, framer.WriterConfig{
		ControlSubject: control.Subject{Name: "Signals"},
		Keys:           p.keys,
		Start:          telem.Now(),
		Authorities:    []control.Authority{control.AuthorityAbsolute},
	})
	if err != nil {
		return nil, err
	}
	requests := confluence.NewStream[framer.WriterRequest](requestBufferSize)
	responses := confluence.NewStream[framer.WriterResponse]()
	sw.InFrom(requests)
	sw.OutTo(responses)
	sw.Flow(
		sCtx,
		confluence.CloseOutputInletsOnExit(),
		confluence.CancelOnFail(),
		confluence.RecoverWithErrOnPanic(),
	)
	sCtx.Go(func(context.Context) error {
		for res := range responses.Outlet() {
			p.cfg.L.Error(
				"unexpected change channel writer response",
				zap.Int("seq_num", res.SeqNum),
				zap.Error(res.Err),
			)
		}
		return nil
	}, signal.WithKey("responses"))
	return &changeWriter{
		feeds:    p.feeds,
		L:        p.cfg.L,
		requests: requests,
		stopped:  sCtx.Stopped(),
	}, nil
}

// writeCommits writes each commit to w until ctx ends or w stops, then closes w.
func (p *Provider) writeCommits(ctx context.Context, w *changeWriter) {
	disconnect := p.cfg.DB.Observe().OnChange(w.write)
	p.markReady()
	select {
	case <-ctx.Done():
	case <-w.stopped:
	}
	disconnect()
	w.close()
}

// Close makes a running Run write the frames it holds and return, and waits for it. A
// pipeline of PublishFromObservable that Run has not started drops its changes. Close
// is safe to call concurrently with Run.
func (p *Provider) Close() error {
	p.mu.Lock()
	p.mu.closed = true
	p.endObservedLocked()
	if p.mu.stop != nil {
		p.mu.stop(errors.New("signals provider closed"))
	}
	p.mu.Unlock()
	p.mu.running.Wait()
	_, err := p.guard.Close()
	return err
}

// changeWriter writes each commit of a DB to the change channels as one frame.
type changeWriter struct {
	feeds []feed
	L     *alamos.Logger
	// mu guards closed and requests, so a frame never goes to a closed writer.
	mu       sync.Mutex
	closed   bool
	requests confluence.Inlet[framer.WriterRequest]
	// stopped closes when the writer stops.
	stopped <-chan struct{}
}

func (w *changeWriter) write(ctx context.Context, c gorp.Commit) {
	var fr framer.Frame
	for _, f := range w.feeds {
		fr = f.append(c, fr)
	}
	if fr.Empty() {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return
	}
	select {
	case w.requests.Inlet() <- framer.WriterRequest{
		Command: framer.WriterCommandWrite,
		Frame:   fr,
	}:
	case <-w.stopped:
		w.L.Error("change channel writer stopped", zap.Uint64("commit", c.Seq))
	}
}

// close stops writing commits, so that the writer closes once it writes the frames it
// holds.
func (w *changeWriter) close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.closed = true
	w.requests.Close()
}
