// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation

import (
	"context"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/service/framer/calculation/calculator"
	"github.com/synnaxlabs/synnax/pkg/service/framer/writer"
	"github.com/synnaxlabs/x/address"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/confluence/plumber"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

type group struct {
	wait             func() error
	cancel           context.CancelFunc
	stopped          <-chan struct{}
	streamer         framer.Streamer
	streamerRequests confluence.Inlet[framer.StreamerRequest]
	Calculators      calculator.Group
}

// Close stops the pipeline of g and closes its calculators. It returns no error for a
// pipeline that the end of its context stopped.
func (g *group) Close(ctx context.Context) error {
	g.streamerRequests.Close()
	err := errors.Skip(g.wait(), context.Canceled)
	g.cancel()
	return errors.Join(err, g.Calculators.Close(ctx))
}

// ended reports whether the pipeline of g stopped. A pipeline that nothing closed or
// replaced stops only on an error or at the end of its context.
func (g *group) ended() bool {
	select {
	case <-g.stopped:
		return true
	default:
		return false
	}
}

// drain waits until g has written the outputs of its last frames, and stops its
// pipeline. Its calculators stay open. Call it once another streamer has replaced the
// streamer of g. It returns no error for a pipeline that the end of its context
// stopped.
func (g *group) drain() error {
	err := errors.Skip(g.wait(), context.Canceled)
	g.streamerRequests.Close()
	g.cancel()
	return err
}

type groupConfig struct {
	alamos.Instrumentation
	framer      *framer.Service
	writer      *writer.Service
	report      calculator.Report
	calculators calculator.Group
	// replaces holds the running groups that the group takes the place of. It can take
	// calculators from them.
	replaces []*group
	// restartInterval is how long the group waits before it restarts a pipeline that
	// panicked.
	restartInterval telem.TimeSpan
}

var _ config.Config[groupConfig] = (*groupConfig)(nil)

func (c groupConfig) Override(other groupConfig) groupConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.framer = override.Nil(c.framer, other.framer)
	c.writer = override.Nil(c.writer, other.writer)
	c.calculators = override.Slice(c.calculators, other.calculators)
	c.replaces = override.Slice(c.replaces, other.replaces)
	c.report = override.Nil(c.report, other.report)
	c.restartInterval = override.Numeric(c.restartInterval, other.restartInterval)
	return c
}

func (c groupConfig) Validate() error {
	v := validate.New()
	v.NotNil("framer", c.framer)
	v.NotNil("writer", c.writer)
	v.NotEmptySlice("calculators", c.calculators)
	v.NotNil("report", c.report)
	v.Positive("restart_interval", c.restartInterval)
	return v.Error()
}

const (
	defaultPipelineBufferSize                 = 500
	streamerAddr              address.Address = "streamer"
	calculatorAddr            address.Address = "calculator"
	writerAddr                address.Address = "writer"
	writerObserverAddr        address.Address = "writer_observer"
)

// errNotOpened is the error of a group whose pipeline stopped before it got its source.
var errNotOpened = errors.New("calculation group stopped before it opened")

// openGroup opens a group whose pipeline runs on ctx until the group closes. Each frame
// reaches the replaced groups or the new one, never both and never none. The new group
// runs its first frame once the replaced ones have written their last output, so a
// calculator that moves keeps its state and the order of its frames. When openGroup
// fails, the calculators stay open. The replaced groups then still run, unless ctx
// ended, the relay stopped, or the pipeline stopped after it took their place.
func openGroup(ctx context.Context, cfgs ...groupConfig) (*group, error) {
	cfg, err := config.New(groupConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}

	strm, wrt, err := openStreams(ctx, cfg)
	if err != nil {
		return nil, err
	}
	streamerRequests := confluence.NewStream[framer.StreamerRequest](10)
	strm.InFrom(streamerRequests)
	opened, start := make(chan struct{}), make(chan struct{})
	p := newGroupPipeline(cfg, strm, wrt, &transform{
		streamerRequests: streamerRequests,
		calculators:      cfg.calculators,
		report:           cfg.report,
		opened:           opened,
		start:            start,
	})
	sCtx, cancel := signal.WithCancel(
		ctx,
		signal.WithInstrumentation(cfg.Instrumentation),
	)
	p.Flow(
		sCtx,
		confluence.CloseOutputInletsOnExit(),
		confluence.WithRetryOnPanic(),
		confluence.WithBaseRetryInterval(cfg.restartInterval.Duration()),
	)

	g := &group{
		wait:             sCtx.Wait,
		cancel:           cancel,
		stopped:          sCtx.Stopped(),
		streamer:         strm,
		streamerRequests: streamerRequests,
		Calculators:      cfg.calculators,
	}
	// Waiting for the source streamer's open ack means a source write issued after
	// openGroup returns reaches the calculators, and that the replaced groups get no
	// more frames.
	select {
	case <-opened:
	case <-g.stopped:
		streamerRequests.Close()
		cancel()
		return nil, errors.Join(errNotOpened, g.wait())
	}
	for _, old := range cfg.replaces {
		// The new group has the place of old, so an error of old does not stop it.
		if err := old.drain(); err != nil {
			cfg.L.Error("replaced group pipeline failed", zap.Error(err))
		}
	}
	close(start)
	cfg.L.Debug("group pipeline opened successfully",
		zap.Int("calculator_count", len(cfg.calculators)),
	)
	return g, nil
}

// openStreams opens the streamer of the channels that the calculators of cfg read and
// the writer of those that they write.
func openStreams(
	ctx context.Context,
	cfg groupConfig,
) (framer.Streamer, writer.StreamWriter, error) {
	readKeys := cfg.calculators.ReadFrom()
	writeKeys := cfg.calculators.WriteTo()

	cfg.L.Debug("opening group pipeline",
		zap.Int("calculator_count", len(cfg.calculators)),
		zap.Int("read_channel_count", len(readKeys)),
		zap.Int("write_channel_count", len(writeKeys)),
	)

	replaces := make([]framer.Streamer, len(cfg.replaces))
	for i, old := range cfg.replaces {
		replaces[i] = old.streamer
	}
	strm, err := cfg.framer.NewStreamer(framer.StreamerConfig{
		Keys:        readKeys,
		SendOpenAck: new(true),
		Replaces:    replaces,
	})
	if err != nil {
		return nil, nil, err
	}

	wrt, err := cfg.writer.NewStream(ctx, writer.Config{
		ControlSubject: control.Subject{Name: "Calculation"},
		Keys:           writeKeys,
		Start:          telem.Now(),
		Aligned:        new(true),
	})
	if err != nil {
		return nil, nil, err
	}
	return strm, wrt, nil
}

// newGroupPipeline returns a pipeline that streams the reads of the calculators of the
// group into c and writes its output with wrt.
func newGroupPipeline(
	cfg groupConfig,
	strm framer.Streamer,
	wrt writer.StreamWriter,
	c *transform,
) *plumber.Pipeline {
	p := plumber.New()
	p.SetSource[framer.StreamerResponse](streamerAddr, strm)
	p.SetSegment[framer.WriterRequest, framer.WriterResponse](writerAddr, wrt)
	p.SetSegment[framer.StreamerResponse, framer.WriterRequest](calculatorAddr, c)
	o := confluence.NewObservableSubscriber[framer.WriterResponse]()
	o.OnChange(func(ctx context.Context, res framer.WriterResponse) {
		cfg.L.DPanic("write of calculated channel value failed", zap.Error(res.Err))
	})
	p.SetSink[framer.WriterResponse](writerObserverAddr, o)
	p.MustConnect[framer.StreamerResponse](
		streamerAddr,
		calculatorAddr,
		defaultPipelineBufferSize,
	)
	p.MustConnect[framer.WriterRequest](
		calculatorAddr,
		writerAddr,
		defaultPipelineBufferSize,
	)
	p.MustConnect[framer.WriterResponse](
		writerAddr,
		writerObserverAddr,
		defaultPipelineBufferSize,
	)
	return p
}
