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
	"io"
	"sync"

	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
	"golang.org/x/sync/errgroup"
)

// Change is one sample that PublishFromObservable writes to the set channel, or to the
// delete channel when Deleted is true.
type Change struct {
	// Sample is the sample, encoded for the data type of its channel.
	Sample []byte
	// Deleted is true when the sample belongs to the delete channel.
	Deleted bool
}

// ObservablePublisherConfig is the configuration for opening a Signals pipeline that
// subscribes to the provided observable and writes changes to the provided channels.
// Prefer PublishTable for the changes of a Gorp table.
type ObservablePublisherConfig struct {
	// Observable is the observable used to subscribe to changes.
	//
	// [REQUIRED]
	Observable observe.Observable[[]Change]
	// Name is an optional name for the Signals pipeline, used for debugging purposes.
	//
	// [OPTIONAL]
	Name string
	// SetChannel is the channel used to propagate set operations. Only Name and
	// DataType need to be provided. The config will automatically set the key to
	// channel.FreeKey and Virtual to true. Leave Name empty to disable the set channel;
	// in that case sets from the observable are dropped.
	//
	// [OPTIONAL] - SetChannel or DeleteChannel is required.
	SetChannel channel.Channel
	// DeleteChannel is the channel used to propagate delete operations. Only Name and
	// DataType need to be provided. The config will automatically set the key to
	// channel.FreeKey and Virtual to true. Leave Name empty to disable the delete
	// channel; in that case deletes from the observable are dropped.
	//
	// [OPTIONAL] - SetChannel or DeleteChannel is required.
	DeleteChannel channel.Channel
}

var _ config.Config[ObservablePublisherConfig] = ObservablePublisherConfig{}

const (
	nonVirtual = "Signals can only work with virtual free channels. Received false for %s"
	nonFree    = "Signals can only work with free channels. Received key %s"
)

// requestBufferSize keeps an observable's handler from blocking on send. Handlers run
// inline under the caller's locks, where a stalled send spreads back into the caller.
const requestBufferSize = 300

// Validate implements config.Config.
func (c ObservablePublisherConfig) Validate() error {
	v := validate.New()
	v.Ternary(
		"channels",
		c.SetChannel.Handle == "" && c.DeleteChannel.Handle == "",
		"at least one of set_channel or delete_channel must be provided",
	)
	if c.SetChannel.Handle != "" {
		v.Ternaryf(
			"set_channel.key",
			!c.SetChannel.Free(),
			nonFree,
			c.SetChannel.Key(),
		)
		v.Ternaryf(
			"set_channel.virtual",
			!c.SetChannel.Virtual,
			nonVirtual,
			c.SetChannel.Handle,
		)
	}
	if c.DeleteChannel.Handle != "" {
		v.Ternaryf(
			"delete_channel.key",
			!c.DeleteChannel.Free(),
			nonFree,
			c.DeleteChannel.Key(),
		)
		v.Ternaryf(
			"delete_channel.virtual",
			!c.DeleteChannel.Virtual,
			nonVirtual,
			c.DeleteChannel.Handle,
		)
	}
	v.NotNil("observable", c.Observable)
	return v.Error()
}

// Override implements config.Config.
func (c ObservablePublisherConfig) Override(
	other ObservablePublisherConfig,
) ObservablePublisherConfig {
	c.Name = override.If(c.Name, other.Name, c.Name == "")
	c.SetChannel = override.If(
		c.SetChannel,
		other.SetChannel,
		c.SetChannel.Handle == "",
	)
	c.DeleteChannel = override.If(
		c.DeleteChannel, other.DeleteChannel, c.DeleteChannel.Handle == "",
	)
	c.Observable = override.Nil(c.Observable, other.Observable)
	if c.SetChannel.Handle != "" {
		c.SetChannel.Virtual = true
		c.SetChannel.RawKey = channel.FreeKey
	}
	if c.DeleteChannel.Handle != "" {
		c.DeleteChannel.Virtual = true
		c.DeleteChannel.RawKey = channel.FreeKey
	}
	return c
}

// declareObserved declares the set and delete channels of cfg that have a name, fills
// them with the stored channels, makes Publishes report them, and returns their keys.
func (p *Provider) declareObserved(
	ctx context.Context,
	cfg *ObservablePublisherConfig,
) (channel.Keys, error) {
	var channels []*channel.Channel
	for _, ch := range []*channel.Channel{&cfg.SetChannel, &cfg.DeleteChannel} {
		if ch.Handle != "" {
			channels = append(channels, ch)
		}
	}
	declared := make([]channel.Channel, len(channels))
	for i, ch := range channels {
		declared[i] = *ch
	}
	if err := p.declare(ctx, declared); err != nil {
		return nil, err
	}
	for i, ch := range channels {
		*ch = declared[i]
	}
	keys := channel.KeysFromChannels(declared)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.mu.observedKeys.Add(keys...)
	return keys, nil
}

// PublishFromObservable declares the configured channels, subscribes to the
// configured observable, and adds a pipeline that writes its changes to the channels.
// Run runs the pipeline. Before Run starts it, the pipeline holds each change in
// memory, and Run writes them first. The pipeline stops when Run returns or the
// returned io.Closer closes. When its writer fails to open or stops with an error, Run
// stops and returns the error, and the io.Closer does not. An error response of the
// writer is only logged. Once Run returns or Close is called, PublishFromObservable
// returns an error.
func (p *Provider) PublishFromObservable(
	ctx context.Context,
	cfgs ...ObservablePublisherConfig,
) (io.Closer, error) {
	cfg, err := config.New(ObservablePublisherConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	name := cfg.Name
	if name == "" {
		if cfg.SetChannel.Handle != "" {
			name = cfg.SetChannel.Handle
		} else {
			name = cfg.DeleteChannel.Handle
		}
	}
	keys, err := p.declareObserved(ctx, &cfg)
	if err != nil {
		return nil, err
	}
	o := &observed{
		name:    name,
		keys:    keys,
		encode:  encodeChanges(cfg.SetChannel, cfg.DeleteChannel),
		closed:  make(chan struct{}),
		stopped: make(chan struct{}),
	}
	o.disconnect = cfg.Observable.OnChange(o.write)
	if err = p.register(o); err != nil {
		o.disconnect()
		return nil, err
	}
	return o, nil
}

// register adds o to the pipelines that Run starts.
func (p *Provider) register(o *observed) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.mu.closed || p.mu.observedEnded {
		return errors.New("[signals] - cannot publish an observable after Run or Close")
	}
	p.mu.observed = append(p.mu.observed, o)
	select {
	case p.wake <- struct{}{}:
	default:
	}
	return nil
}

// takeObserved returns the pipelines that Run has not started.
func (p *Provider) takeObserved() []*observed {
	p.mu.Lock()
	defer p.mu.Unlock()
	taken := p.mu.observed
	p.mu.observed = nil
	return taken
}

// endObservedLocked makes register fail, and makes each pipeline that Run has not
// started drop its changes. The caller must hold p.mu.
func (p *Provider) endObservedLocked() {
	p.mu.observedEnded = true
	for _, o := range p.mu.observed {
		o.abandon()
	}
	p.mu.observed = nil
}

// runObserved runs each pipeline of PublishFromObservable on ctx, also one added while
// it runs, until ctx ends or a pipeline fails. It then stops every pipeline, waits for
// them, and returns the first error.
func (p *Provider) runObserved(ctx context.Context) error {
	g, ctx := errgroup.WithContext(ctx)
	for {
		for _, o := range p.takeObserved() {
			g.Go(func() error { return p.runPipeline(ctx, o) })
		}
		select {
		case <-ctx.Done():
			p.mu.Lock()
			p.endObservedLocked()
			p.mu.Unlock()
			return g.Wait()
		case <-p.wake:
		}
	}
}

// runPipeline runs the pipeline of o until ctx ends, o closes, or the writer stops. It
// returns the error of a writer that fails to open or stops with an error.
func (p *Provider) runPipeline(ctx context.Context, o *observed) error {
	sCtx, cancel := signal.WithCancel(
		ctx,
		signal.WithInstrumentation(p.cfg.Child(o.name)),
	)
	defer cancel()
	if !o.begin(cancel) {
		return nil
	}
	defer o.end()
	err := p.flowPipeline(sCtx, o)
	if err == nil {
		err = sCtx.Wait()
	}
	return errors.Wrapf(
		errors.Skip(err, context.Canceled), "signals pipeline %s failed", o.name,
	)
}

// flowPipeline opens the writer of o on sCtx, writes the changes that o holds, and then
// gives each new change of o to the writer.
func (p *Provider) flowPipeline(sCtx signal.Context, o *observed) error {
	w, err := p.cfg.Framer.NewStreamWriter(sCtx, framer.WriterConfig{
		ControlSubject: control.Subject{Name: "Signals"},
		Keys:           o.keys,
		Start:          telem.Now(),
		Authorities:    []control.Authority{control.AuthorityAbsolute},
	})
	if err != nil {
		return err
	}
	requests := confluence.NewStream[framer.WriterRequest](requestBufferSize)
	responses := confluence.NewStream[framer.WriterResponse](10)
	w.InFrom(requests)
	w.OutTo(responses)
	w.Flow(
		sCtx,
		confluence.CloseOutputInletsOnExit(),
		confluence.CancelOnFail(),
		confluence.RecoverWithErrOnPanic(),
	)
	sCtx.Go(func(context.Context) error {
		for res := range responses.Outlet() {
			p.cfg.L.Error(
				"unexpected writer response",
				zap.Int("seq_num", res.SeqNum),
				zap.Error(res.Err),
			)
		}
		return nil
	}, signal.WithKey("responses"))
	o.attach(sCtx.Done(), requests.Inlet())
	return nil
}

// observed is one pipeline of PublishFromObservable. It implements io.Closer.
type observed struct {
	name       string
	keys       channel.Keys
	encode     func([]Change) (framer.WriterRequest, bool)
	disconnect observe.Disconnect
	// closed closes on Close, so that a blocked send returns.
	closed    chan struct{}
	closeOnce sync.Once
	// stopped closes once a started pipeline stops.
	stopped chan struct{}
	mu      struct {
		sync.Mutex
		// pending holds the requests that wait for the writer.
		pending []framer.WriterRequest
		// requests is the inlet of the writer, nil until the writer opens.
		requests chan<- framer.WriterRequest
		// started is true once Run starts the pipeline.
		started bool
		// ended is true once the pipeline stops or can no longer start, so that new
		// changes drop.
		ended  bool
		cancel context.CancelFunc
	}
}

var _ io.Closer = (*observed)(nil)

// write gives the request of changes to the writer. Before the writer opens, it holds
// the request. It never blocks while the writer is not open.
func (o *observed) write(_ context.Context, changes []Change) {
	req, ok := o.encode(changes)
	if !ok {
		return
	}
	o.mu.Lock()
	if o.mu.ended {
		o.mu.Unlock()
		return
	}
	if o.mu.requests == nil {
		o.mu.pending = append(o.mu.pending, req)
		o.mu.Unlock()
		return
	}
	requests := o.mu.requests
	o.mu.Unlock()
	select {
	case requests <- req:
	case <-o.stopped:
	case <-o.closed:
	}
}

// begin marks the pipeline started, and stores cancel for Close to call. It returns
// false when the pipeline must not start.
func (o *observed) begin(cancel context.CancelFunc) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.mu.ended {
		return false
	}
	o.mu.started = true
	o.mu.cancel = cancel
	return true
}

// attach sends the held requests to requests in order, and then sends each new request
// there. It stops sending when done or o.closed closes.
func (o *observed) attach(done <-chan struct{}, requests chan<- framer.WriterRequest) {
	o.mu.Lock()
	defer o.mu.Unlock()
	pending := o.mu.pending
	o.mu.pending = nil
	for _, req := range pending {
		select {
		case requests <- req:
		case <-done:
			return
		case <-o.closed:
			return
		}
	}
	o.mu.requests = requests
}

// end marks a started pipeline stopped.
func (o *observed) end() {
	o.mu.Lock()
	o.mu.ended = true
	o.mu.pending = nil
	o.mu.requests = nil
	o.mu.Unlock()
	close(o.stopped)
}

// abandon makes a pipeline that never started drop its changes.
func (o *observed) abandon() {
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.mu.started {
		o.mu.ended = true
		o.mu.pending = nil
	}
}

// Close stops the pipeline and waits for it. It always returns nil: Run returns the
// error of the writer. A second Close does nothing.
func (o *observed) Close() error {
	o.closeOnce.Do(func() {
		close(o.closed)
		o.disconnect()
		o.mu.Lock()
		o.mu.ended = true
		o.mu.pending = nil
		started, cancel := o.mu.started, o.mu.cancel
		o.mu.Unlock()
		if !started {
			return
		}
		cancel()
		<-o.stopped
	})
	return nil
}

// encodeChanges returns a transform that encodes changes as a write to set and del. It
// drops the changes for a channel with an empty name.
func encodeChanges(
	set, del channel.Channel,
) func([]Change) (framer.WriterRequest, bool) {
	setEnabled := set.Handle != ""
	deleteEnabled := del.Handle != ""
	return func(changes []Change) (framer.WriterRequest, bool) {
		if len(changes) == 0 {
			return framer.WriterRequest{}, false
		}
		var (
			frame   framer.Frame
			sets    = telem.Series{DataType: set.DataType}
			deletes = telem.Series{DataType: del.DataType}
		)
		for _, ch := range changes {
			if ch.Deleted {
				if deleteEnabled {
					deletes.Data = append(deletes.Data, ch.Sample...)
				}
			} else if setEnabled {
				sets.Data = append(sets.Data, ch.Sample...)
			}
		}
		if len(sets.Data) > 0 {
			frame = frame.Append(set.Key(), sets)
		}
		if len(deletes.Data) > 0 {
			frame = frame.Append(del.Key(), deletes)
		}
		if len(sets.Data) == 0 && len(deletes.Data) == 0 {
			return framer.WriterRequest{}, false
		}
		return framer.WriterRequest{
			Command: framer.WriterCommandWrite,
			Frame:   frame,
		}, true
	}
}
