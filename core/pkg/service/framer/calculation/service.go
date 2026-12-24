// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package calculation runs the calculated channels that streamers and iterators
// request, and writes their output.
package calculation

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/arc/stl/channels"
	stljoin "github.com/synnaxlabs/arc/stl/join"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/compiler"
	calcgraph "github.com/synnaxlabs/synnax/pkg/service/calculation/graph"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/synnax/pkg/service/framer/calculation/calculator"
	"github.com/synnaxlabs/synnax/pkg/service/framer/calculation/graph"
	"github.com/synnaxlabs/synnax/pkg/service/framer/iterator"
	"github.com/synnaxlabs/synnax/pkg/service/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/debounce"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/lifetime"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// legacyStatusChannels are channels used in previous versions to store calculation
// status updates before the status service was introduced.
var legacyStatusChannels = []string{"sy_calculation_status", "sy_calculation_state"}

// Status is an alias for the calculation status type.
type Status = calculation.Status

// ServiceConfig is the configuration for opening the calculation service.
type ServiceConfig struct {
	// DB holds the channels that the service reads, and stores statuses.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Framer is the underlying frame service used to stream cached channel values.
	//
	// [REQUIRED]
	Framer *framer.Service
	// Writer is the service-layer writer service used to open the writers that write
	// calculated samples back to the cluster.
	//
	// [REQUIRED]
	Writer *writer.Service
	// Iterator reads the past values of a calculated channel that another calculation
	// reads.
	//
	// [REQUIRED]
	Iterator *iterator.Service
	// Channel is used to retrieve information about the channels being calculated and
	// to resolve channel symbols for Arc expression compilation.
	//
	// [REQUIRED]
	Channel *channel.Service
	// Calculation holds the calculation of each calculated channel.
	//
	// [REQUIRED]
	Calculation *calculation.Service
	// ChannelGraph reconciles calculated channel definitions. The service subscribes to
	// it for channel changes and reports calculation statuses through it.
	//
	// [REQUIRED]
	ChannelGraph *calcgraph.Graph
	// RetryDelay is the wait before the service compiles a changed calculation again
	// when the channels it reads changed during each compile.
	//
	// [OPTIONAL] - Defaults to 100 milliseconds.
	RetryDelay telem.TimeSpan
	// RestartInterval is how long a calculation group waits before it restarts a
	// pipeline that panicked.
	//
	// [OPTIONAL] - Defaults to 1 second.
	RestartInterval telem.TimeSpan
	// Compile compiles a calculated channel. It is injectable for testing.
	//
	// [OPTIONAL] - Defaults to compiler.Compile.
	Compile func(context.Context, *gorp.DB, ...compiler.Config) (compiler.Module, error)
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL] - Defaults to noop instrumentation.
	alamos.Instrumentation
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("framer", c.Framer)
	v.NotNil("writer", c.Writer)
	v.NotNil("iterator", c.Iterator)
	v.NotNil("channel", c.Channel)
	v.NotNil("calculation", c.Calculation)
	v.NotNil("channel_graph", c.ChannelGraph)
	v.Positive("retry_delay", c.RetryDelay)
	v.Positive("restart_interval", c.RestartInterval)
	return v.Error()
}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.DB = override.Nil(c.DB, other.DB)
	c.Framer = override.Nil(c.Framer, other.Framer)
	c.Writer = override.Nil(c.Writer, other.Writer)
	c.Iterator = override.Nil(c.Iterator, other.Iterator)
	c.Channel = override.Nil(c.Channel, other.Channel)
	c.Calculation = override.Nil(c.Calculation, other.Calculation)
	c.ChannelGraph = override.Nil(c.ChannelGraph, other.ChannelGraph)
	c.RetryDelay = override.Numeric(c.RetryDelay, other.RetryDelay)
	c.RestartInterval = override.Numeric(c.RestartInterval, other.RestartInterval)
	c.Compile = override.Nil(c.Compile, other.Compile)
	return c
}

type Service struct {
	disconnectFromChannelChanges observe.Disconnect
	cfg                          ServiceConfig
	// jobs carries the work that Run does on its own goroutine.
	jobs chan job
	// retryKeys carries the keys of the calculations to compile again.
	retryKeys chan channel.Key
	// stopped closes when Run returns or the Service closes.
	stopped     chan struct{}
	stopStopped func()
	// guard orders Run against Close.
	guard lifetime.Guard
	mu    struct {
		sync.Mutex
		// started is true after Run starts.
		started bool
		// queued holds the jobs that arrive before Run starts.
		queued []func(ctx context.Context) error
	}
	// state is only used by the goroutine of Run.
	state struct {
		graph  *graph.Graph
		groups map[int]*group
		// timeKeys gives the time key of each calculator. The groups share it, since a
		// calculator can move to another group.
		timeKeys calculator.TimeKeys
		// pending counts the requests for each channel that wait for a calculation or a
		// retry.
		pending map[channel.Key]int
		// rejected counts the requests for each channel that the graph did not add. A
		// change to the channel or a retry adds them again.
		rejected map[channel.Key]int
		// retries compiles a changed calculation again after the channels it reads
		// changed during each compile.
		retries *debounce.Keyed[channel.Key]
	}
}

// job is work that Run does on its own goroutine. Run sends the error of do to done.
type job struct {
	do   func(ctx context.Context) error
	done chan error
}

// errStopped is the error of a request after Run returns or the Service closes.
var errStopped = errors.New("calculation service stopped")

// errCanceled is the error of a request that ends before Run takes it.
var errCanceled = errors.New("calculation request canceled before it started")

// errNotStarted marks the error of a request whose calculations the service holds but
// could not start.
var errNotStarted = errors.New("calculation request held but not started")

// OpenService opens the service with the provided configuration. The service must be
// closed when it is no longer needed.
func OpenService(ctx context.Context, cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(
		ServiceConfig{
			RetryDelay:      100 * telem.Millisecond,
			RestartInterval: telem.Second,
		},
		cfgs...,
	)
	if err != nil {
		return nil, err
	}
	g, err := graph.New(graph.Config{
		Instrumentation: cfg.Child("calculation.graph"),
		Channel:         cfg.Channel,
		Calculation:     cfg.Calculation,
		DB:              cfg.DB,
		Compile:         cfg.Compile,
	})
	if err != nil {
		return nil, err
	}

	s := &Service{
		cfg:       cfg,
		jobs:      make(chan job),
		retryKeys: make(chan channel.Key),
		stopped:   make(chan struct{}),
	}
	s.stopStopped = sync.OnceFunc(func() { close(s.stopped) })
	s.state.graph = g
	s.state.groups = make(map[int]*group)
	s.state.pending = make(map[channel.Key]int)
	s.state.rejected = make(map[channel.Key]int)
	s.disconnectFromChannelChanges = cfg.ChannelGraph.Observe().OnChange(s.handleChange)

	if err := cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return cfg.Channel.NewWriter(tx).DeleteManyByNames(
			ctx,
			legacyStatusChannels,
			true,
		)
	}); err != nil {
		cfg.L.Debug("failed to delete legacy status channels", zap.Error(err))
	}

	s.cfg.L.Info("calculation service initialized")

	return s, nil
}

// report saves a status that a calculator, which ran expression, reports for the
// channel with the given key.
func (s *Service) report(
	ctx context.Context,
	key channel.Key,
	expression string,
	st Status,
) bool {
	st.Time = telem.Now()
	if err := s.cfg.ChannelGraph.SetRuntimeStatus(
		ctx,
		key,
		expression,
		&st,
	); err != nil {
		s.cfg.L.Error(
			"failed to set status",
			zap.Error(err),
			zap.Stringer("channel", key),
		)
		return false
	}
	return true
}

// rejectDefinition reports that the Service cannot compile or request ch.
func (s *Service) rejectDefinition(
	ctx context.Context,
	ch channel.Channel,
	message string,
	err error,
) {
	st := &Status{
		Name:        ch.Name,
		Variant:     status.VariantError,
		Message:     message,
		Description: s.cfg.Channel.NameErrors(ctx, err, nil).Error(),
		Time:        telem.Now(),
	}
	s.cfg.L.Warn(st.String())
	if err := s.cfg.ChannelGraph.RejectDefinition(ctx, ch.Key(), st); err != nil {
		s.cfg.L.Error(
			"failed to set status",
			zap.Error(err),
			zap.Stringer("channel", ch.Key()),
		)
	}
}

func (s *Service) clearStatus(ctx context.Context, key channel.Key) {
	if err := s.cfg.ChannelGraph.ClearRuntimeStatus(ctx, key); err != nil {
		s.cfg.L.Error(
			"failed to clear status",
			zap.Error(err),
			zap.Stringer("channel", key),
		)
	}
}

func (s *Service) acceptDefinition(ctx context.Context, key channel.Key) {
	if err := s.cfg.ChannelGraph.AcceptDefinition(ctx, key); err != nil {
		s.cfg.L.Error(
			"failed to clear status",
			zap.Error(err),
			zap.Stringer("channel", key),
		)
	}
}

func (s *Service) handleChange(ctx context.Context, reader calcgraph.Changes) {
	// Don't stop calculating if the channel is deleted. The calculation will be
	// automatically shut down when it is no longer needed.
	var changed []channel.Channel
	for cg := range reader {
		if cg.Kind != gorp.ChangeDelete {
			changed = append(changed, *cg.Value)
		}
	}
	if len(changed) == 0 {
		return
	}
	err := s.do(ctx.Done(), func(ctx context.Context) error {
		return s.applyChanges(ctx, changed)
	})
	// A change after Run stops changes no running calculation.
	if err != nil && !errors.Is(err, errStopped) {
		s.cfg.L.Error("failed to handle channel changes", zap.Error(err))
	}
}

// applyChanges compiles again each of changed that a calculation writes and the service
// calculates. It adds again the pending and rejected requests of each channel that a
// calculation now writes, and the rejected requests of each channel whose calculation
// reads one of changed through other calculations. It holds the requests of a channel
// whose calculation was deleted until a new one writes it. It runs on the goroutine of
// Run, so a request that runs before it cannot keep a deleted calculation.
func (s *Service) applyChanges(ctx context.Context, changed []channel.Channel) error {
	calcs, err := s.cfg.Calculation.Outputs(
		ctx,
		s.cfg.DB,
		channel.VirtualKeys(changed)...,
	)
	if err != nil {
		return err
	}
	// A read that fails after the graph changes would leave its groups unbuilt.
	readers, readerCalcs, err := s.rejectedReaders(
		ctx,
		set.New(channel.KeysFromChannels(changed)...),
	)
	if err != nil {
		return err
	}
	running := s.state.graph.CalculatedKeys()
	rebuild := false
	for _, ch := range changed {
		c, calculated := calcs[ch.Key()]
		switch {
		case calculated:
			// The graph can hold ch as a dependency of another calculation while
			// requests wait on ch, so the change can be for an update and a request.
			s.update(ctx, ch, c)
			if s.requestWaiting(ctx, ch, c) {
				rebuild = true
			}
		case s.state.graph.Contains(ch.Key()):
			// The calculation was deleted, so its requests wait for a new one.
			n := s.state.graph.Requests(ch.Key())
			for range n {
				if _, err := s.state.graph.Remove(ch.Key()); err != nil {
					s.cfg.L.Error("failed to remove a deleted calculation",
						zap.Error(err), zap.Stringer("channel", ch.Key()))
				}
			}
			s.state.pending[ch.Key()] += n
			rebuild = true
		}
	}
	for _, ch := range readers {
		if s.requestWaiting(ctx, ch, readerCalcs[ch.Key()]) {
			rebuild = true
		}
	}
	if !rebuild {
		return nil
	}
	return s.start(ctx, running)
}

// update compiles ch again when the service calculates it. When the channels that ch
// reads changed during each compile, update keeps the running calculation and
// schedules a retry.
func (s *Service) update(
	ctx context.Context,
	ch channel.Channel,
	c calculation.Calculation,
) {
	if !s.state.graph.Contains(ch.Key()) {
		return
	}
	err := s.updateCalculation(ctx, ch, c)
	switch {
	case err == nil:
		s.acceptDefinition(ctx, ch.Key())
	case errors.Is(err, resolver.ErrLookupsChanged):
		s.retryLater(ch.Key())
	// A cancelled compile says nothing about the definition of ch.
	case ctx.Err() == nil:
		s.rejectDefinition(ctx, ch, "Failed to compile calculation", err)
	}
}

// retryLater schedules a retry of key. A retry scheduled while Run stops is dropped
// with the rest of the work of Run.
func (s *Service) retryLater(key channel.Key) {
	if err := errors.Skip(
		s.state.retries.Trigger(key),
		debounce.ErrStopped,
	); err != nil {
		s.cfg.L.Error("failed to schedule calculation retry",
			zap.Error(err), zap.Stringer("channel", key))
	}
}

// request adds n requests for ch to the graph. When the channels that ch reads changed
// during each compile, request holds the requests as pending and schedules a retry. It
// counts the requests that the graph rejects, so that their removal keeps the other
// ones. The first failure holds each request not yet added, so a definition that fails
// compiles once.
func (s *Service) request(
	ctx context.Context,
	ch channel.Channel,
	c calculation.Calculation,
	n int,
) {
	for added := range n {
		err := s.state.graph.Add(ctx, ch, c)
		if err == nil {
			continue
		}
		if errors.Is(err, resolver.ErrLookupsChanged) {
			s.state.pending[ch.Key()] += n - added
			s.retryLater(ch.Key())
			return
		}
		s.state.rejected[ch.Key()] += n - added
		if ctx.Err() == nil {
			s.rejectDefinition(ctx, ch, "Failed to request calculation", err)
		}
		return
	}
}

// requestWaiting adds again each pending or rejected request for ch, and reports
// whether ch had one.
func (s *Service) requestWaiting(
	ctx context.Context,
	ch channel.Channel,
	c calculation.Calculation,
) bool {
	n := s.state.pending[ch.Key()] + s.state.rejected[ch.Key()]
	if n == 0 {
		return false
	}
	delete(s.state.pending, ch.Key())
	delete(s.state.rejected, ch.Key())
	s.request(ctx, ch, c, n)
	return true
}

// rejectedReaders returns each channel not in changed with a rejected request whose
// calculation reads a channel in changed through other calculations, and the
// calculations that write them. A change notifies only the direct readers of a channel,
// so a rejected request of a reader further down waits for it.
func (s *Service) rejectedReaders(
	ctx context.Context,
	changed set.Set[channel.Key],
) ([]channel.Channel, map[channel.Key]calculation.Calculation, error) {
	var keys []channel.Key
	for key := range s.state.rejected {
		if !changed.Contains(key) {
			keys = append(keys, key)
		}
	}
	if len(keys) == 0 {
		return nil, nil, nil
	}
	var (
		readers []channel.Channel
		calcs   map[channel.Key]calculation.Calculation
	)
	err := s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
		if calcs, err = s.cfg.Calculation.Outputs(ctx, snap, keys...); err != nil {
			return err
		}
		var found []channel.Key
		for key, c := range calcs {
			reads, err := s.readsAny(ctx, snap, c, changed)
			if err != nil {
				return err
			}
			if reads {
				found = append(found, key)
			}
		}
		if len(found) == 0 {
			return nil
		}
		return s.cfg.Channel.NewRetrieve().
			Where(channel.MatchKeys(found...)).
			Entries(&readers).
			Exec(ctx, snap)
	})
	if err != nil {
		return nil, nil, err
	}
	return readers, calcs, nil
}

// readsAny reports whether c reads a channel in keys, directly or through the
// calculations that write the channels it reads.
func (s *Service) readsAny(
	ctx context.Context,
	snap gorp.Snapshot,
	c calculation.Calculation,
	keys set.Set[channel.Key],
) (bool, error) {
	seen := make(set.Set[channel.Key])
	next := c.Reads
	for len(next) > 0 {
		var unseen []channel.Key
		for _, key := range next {
			if keys.Contains(key) {
				return true, nil
			}
			if !seen.Contains(key) {
				seen.Add(key)
				unseen = append(unseen, key)
			}
		}
		calcs, err := s.cfg.Calculation.Outputs(ctx, snap, unseen...)
		if err != nil {
			return false, err
		}
		next = nil
		for _, read := range calcs {
			next = append(next, read.Reads...)
		}
	}
	return false, nil
}

// releaseUnheld removes one request for the channel with key from counts, and
// returns false when counts holds none.
func releaseUnheld(counts map[channel.Key]int, key channel.Key) bool {
	if counts[key] == 0 {
		return false
	}
	if counts[key]--; counts[key] == 0 {
		delete(counts, key)
	}
	return true
}

// start clears the status of each calculation not in running and starts the groups of
// the graph.
func (s *Service) start(ctx context.Context, running set.Set[channel.Key]) error {
	// A calculation that already runs owns its status, so only a new one clears it.
	// Dependencies start with the channel that reads them.
	for k := range s.state.graph.CalculatedKeys() {
		if !running.Contains(k) {
			s.clearStatus(ctx, k)
		}
	}
	return s.rebuildGroups(ctx)
}

// retry runs update on the stored definition of the channel with key, then adds its
// pending and rejected requests again.
func (s *Service) retry(ctx context.Context, key channel.Key) {
	var ch channel.Channel
	err := s.cfg.Channel.NewRetrieve().
		Where(channel.MatchKeys(key)).
		Entry(&ch).
		Exec(ctx, s.cfg.DB)
	if err != nil {
		if !errors.Is(err, query.ErrNotFound) && ctx.Err() == nil {
			s.cfg.L.Error("failed to retry calculation",
				zap.Error(err), zap.Stringer("channel", key))
			s.retryLater(key)
		}
		return
	}
	calcs, err := s.cfg.Calculation.Outputs(ctx, s.cfg.DB, key)
	if err != nil {
		if ctx.Err() == nil {
			s.cfg.L.Error("failed to retry calculation",
				zap.Error(err), zap.Stringer("channel", key))
			s.retryLater(key)
		}
		return
	}
	c, ok := calcs[key]
	if !ok {
		return
	}
	// Another request can add the channel while its own request is pending, so the
	// retry can be for an update and a request at once.
	s.update(ctx, ch, c)
	running := s.state.graph.CalculatedKeys()
	if !s.requestWaiting(ctx, ch, c) {
		return
	}
	if err := s.start(ctx, running); err != nil {
		s.cfg.L.Error("failed to start calculation",
			zap.Error(err), zap.Stringer("channel", key))
	}
}

func (s *Service) updateCalculation(
	ctx context.Context,
	ch channel.Channel,
	c calculation.Calculation,
) error {
	s.cfg.L.Debug("updating calculation",
		zap.String("channel", ch.Key().String()),
		zap.String("reason", "channel definition changed"),
	)
	if err := s.state.graph.Update(ctx, ch, c); err != nil {
		return err
	}
	return s.rebuildGroups(ctx)
}

// load returns the samples of ch before the first live ones. It computes those of a
// calculated channel from its stored inputs. It returns none for a channel whose live
// values depend on when its calculation started, or that reads a channel with no stored
// samples.
func (s *Service) load(
	ctx context.Context,
	ch channel.Channel,
	at, before telem.TimeStamp,
	count int64,
) ([]stljoin.Part, error) {
	if !ch.Virtual {
		return calculation.SamplesFrom(ctx, s.cfg.Framer, ch, at, before, count)
	}
	keys := channel.Keys{ch.Key()}
	cumulative, err := s.cfg.Calculation.Cumulative(ctx, s.cfg.DB, keys)
	if err != nil || len(cumulative) > 0 {
		return nil, err
	}
	parts, err := calculation.SamplesOf(ch, at, count, func(
		chunkSize int64,
	) (calculation.SampleIterator, error) {
		return s.cfg.Iterator.Open(ctx, iterator.Config{
			Keys:      keys,
			Bounds:    telem.TimeRange{Start: telem.TimeStampMin, End: before},
			ChunkSize: chunkSize,
		})
	})
	if errors.Is(err, query.ErrUnsupported) {
		return nil, nil
	}
	return parts, err
}

func (s *Service) openCalculator(
	ctx context.Context,
	mod compiler.Module,
) (*calculator.Calculator, error) {
	failed, err := s.cfg.ChannelGraph.Failed(ctx, mod.Channel.Key())
	if err != nil {
		return nil, err
	}
	calc, err := calculator.Open(
		ctx,
		calculator.Config{
			Module:   mod,
			TimeKeys: &s.state.timeKeys,
			Failed:   failed,
			Load:     s.load,
		},
	)
	if err != nil {
		return nil, errors.Wrapf(
			err, "failed to open calculator for channel %s", mod.Channel,
		)
	}
	return calc, nil
}

func groupEquals(mods []compiler.Module, g *group) bool {
	return g != nil && slices.EqualFunc(
		mods,
		g.Calculators,
		func(m compiler.Module, c *calculator.Calculator) bool {
			return sameModule(m, c.Module())
		},
	)
}

// sameModule reports whether a and b run the same calculation on channels of the same
// types and clocks. The names of the channels can differ.
func sameModule(a, b compiler.Module) bool {
	return a.Channel.Equals(b.Channel, "Name") &&
		sameCalculation(a.Calculation, b.Calculation) &&
		a.Clock == b.Clock &&
		a.Primary == b.Primary &&
		digests(a).Equal(digests(b))
}

// digests returns the digest of each channel that m touches, without its name.
func digests(m compiler.Module) set.Set[channels.Digest] {
	ds := make(set.Set[channels.Digest], len(m.Dependencies.ChannelDigests))
	for _, d := range m.Dependencies.ChannelDigests {
		d.Name = ""
		ds.Add(d)
	}
	return ds
}

// sameCalculation reports whether a and b compute the same samples into the same
// output.
func sameCalculation(a, b calculation.Calculation) bool {
	return a.Key == b.Key &&
		a.Output == b.Output &&
		a.Expression == b.Expression &&
		samePointee(a.Primary, b.Primary) &&
		slices.EqualFunc(a.Operations, b.Operations, sameOperation)
}

func sameOperation(a, b calculation.Operation) bool {
	switch av := a.Variant.(type) {
	case calculation.MinOperation:
		bv, ok := b.Variant.(calculation.MinOperation)
		return ok && sameWindow(av.Window, bv.Window)
	case calculation.MaxOperation:
		bv, ok := b.Variant.(calculation.MaxOperation)
		return ok && sameWindow(av.Window, bv.Window)
	case calculation.AvgOperation:
		bv, ok := b.Variant.(calculation.AvgOperation)
		return ok && sameWindow(av.Window, bv.Window)
	case calculation.DerivativeOperation:
		_, ok := b.Variant.(calculation.DerivativeOperation)
		return ok
	default:
		panic(fmt.Sprintf("operation of unknown type %T", a.Variant))
	}
}

func sameWindow(a, b calculation.Window) bool {
	return samePointee(a.Duration, b.Duration) && samePointee(a.Reset, b.Reset)
}

func samePointee[T comparable](a, b *T) bool {
	return a == b || (a != nil && b != nil && *a == *b)
}

// updateGroup makes the group with key run mods, in the place of its running group and
// of merged, the keys of the groups that merge into it. A calculator that already runs
// a module of mods moves to the new group with its state, unless its pipeline ended.
// When updateGroup fails, it changes no group of the state. A group that then ended
// opens again at the next update.
func (s *Service) updateGroup(
	ctx context.Context,
	key int,
	mods []compiler.Module,
	merged []int,
) error {
	g := s.state.groups[key]
	if len(merged) == 0 && groupEquals(mods, g) && !g.ended() {
		return nil
	}
	replaces := make([]*group, 0, len(merged)+1)
	for _, k := range merged {
		replaces = append(replaces, s.state.groups[k])
	}
	if g != nil {
		replaces = append(replaces, g)
	}
	calculators, leaving := takeCalculators(replaces, mods)
	var opened calculator.Group
	for i, m := range mods {
		if calculators[i] != nil {
			continue
		}
		c, err := s.openCalculator(ctx, m)
		if err != nil {
			return errors.Join(err, opened.Close(ctx))
		}
		calculators[i] = c
		opened = append(opened, c)
	}
	g, err := openGroup(
		ctx,
		groupConfig{
			Instrumentation: s.cfg.Child("group"),
			calculators:     calculators,
			replaces:        replaces,
			report:          s.report,
			framer:          s.cfg.Framer,
			writer:          s.cfg.Writer,
			restartInterval: s.cfg.RestartInterval,
		},
	)
	if err != nil {
		return errors.Join(err, opened.Close(ctx))
	}
	s.state.groups[key] = g
	for _, k := range merged {
		delete(s.state.groups, k)
	}
	s.cfg.L.Info("group started",
		zap.Int("group_id", key),
		zap.Int("replaced_group_count", len(replaces)),
		zap.Int("opened_calculator_count", len(opened)),
		zap.Stringers("calculators", calculators),
	)
	// The new group runs, so a calculator that fails to close does not fail the update.
	if err := leaving.Close(ctx); err != nil {
		s.cfg.L.Error("failed to close calculators", zap.Error(err))
	}
	return nil
}

// takeCalculators returns the calculators of replaces that run mods and can move, each
// at the index of its module, with nil for the other modules. leaving holds the other
// calculators of replaces.
func takeCalculators(
	replaces []*group,
	mods []compiler.Module,
) (calculators, leaving calculator.Group) {
	calculators = make(calculator.Group, len(mods))
	index := make(map[channel.Key]int, len(mods))
	for i, m := range mods {
		index[m.Channel.Key()] = i
	}
	for _, old := range replaces {
		for _, c := range old.Calculators {
			i, ok := index[c.Channel().Key()]
			if ok && calculators[i] == nil && !old.ended() &&
				sameModule(mods[i], c.Module()) {
				calculators[i] = c
			} else {
				leaving = append(leaving, c)
			}
		}
	}
	return calculators, leaving
}

func (s *Service) rebuildGroups(ctx context.Context) error {
	groups := s.state.graph.CalculateGrouped()
	s.cfg.L.Debug("rebuilding groups",
		zap.Int("new_group_count", len(groups)),
		zap.Int("current_group_count", len(s.state.groups)),
	)
	groupOf := make(map[channel.Key]int)
	for k, mods := range groups {
		for _, m := range mods {
			groupOf[m.Channel.Key()] = k
		}
	}
	// merged holds the keys of the running groups that merge into each group of the
	// graph.
	merged := make(map[int][]int)
	for k, g := range s.state.groups {
		if _, ok := groups[k]; ok {
			continue
		}
		if into, ok := mergedInto(g, groupOf); ok {
			merged[into] = append(merged[into], k)
			continue
		}
		s.cfg.L.Info("group stopping",
			zap.Int("group_id", k),
			zap.String("reason", "no longer in group allocation"),
		)
		delete(s.state.groups, k)
		// An error of a group that nothing needs does not stop the update of the
		// others.
		if err := g.Close(ctx); err != nil {
			s.cfg.L.Error(
				"failed to close group",
				zap.Int("group_id", k),
				zap.Error(err),
			)
		}
	}
	for k, mods := range groups {
		if err := s.updateGroup(ctx, k, mods, merged[k]); err != nil {
			return err
		}
	}
	return nil
}

// mergedInto returns the group that now holds a calculation of g, from groupOf, the
// group of each output. The graph moves every calculation of a group that merges to one
// group.
func mergedInto(g *group, groupOf map[channel.Key]int) (int, bool) {
	for _, c := range g.Calculators {
		if k, ok := groupOf[c.Channel().Key()]; ok {
			return k, true
		}
	}
	return 0, false
}

// Run runs the requested calculations until ctx ends, and then stops them without a
// drain. A request made before Run starts runs when Run starts, and a request made
// after Run returns fails. A second Run, or a Run after Close, returns an error.
func (s *Service) Run(ctx context.Context) (err error) {
	if err := s.guard.Begin(); err != nil {
		return err
	}
	defer s.guard.End()
	if s.state.retries, err = debounce.NewKeyed(debounce.KeyedConfig[channel.Key]{
		Delay:    s.cfg.RetryDelay.Duration(),
		MaxDelay: s.cfg.RetryDelay.Duration() * 4,
		Callback: func(ctx context.Context, key channel.Key) {
			select {
			case s.retryKeys <- key:
			case <-ctx.Done():
			}
		},
	}); err != nil {
		return err
	}
	retriesCtx, stopRetries := context.WithCancelCause(ctx)
	retriesDone := make(chan error, 1)
	go func() { retriesDone <- s.state.retries.Run(retriesCtx) }()
	defer func() {
		stopRetries(errStopped)
		err = errors.Join(err, <-retriesDone)
	}()
	s.mu.Lock()
	s.mu.started = true
	queued := s.mu.queued
	s.mu.queued = nil
	s.mu.Unlock()
	for _, do := range queued {
		if err := do(ctx); err != nil {
			s.cfg.L.Error("failed to start queued calculation request", zap.Error(err))
		}
	}
	for {
		select {
		case j := <-s.jobs:
			j.done <- j.do(ctx)
		case key := <-s.retryKeys:
			s.retry(ctx, key)
		case <-ctx.Done():
			s.stopStopped()
			for k, g := range s.state.groups {
				delete(s.state.groups, k)
				err = errors.Join(err, g.Close(ctx))
			}
			return err
		}
	}
}

// do runs f on the goroutine of Run and returns its error. Before Run starts, do queues
// f for Run and returns nil. do returns errStopped after Run returns or the Service
// closes, and errCanceled when cancel closes before Run takes f.
func (s *Service) do(cancel <-chan struct{}, f func(ctx context.Context) error) error {
	s.mu.Lock()
	select {
	case <-s.stopped:
		s.mu.Unlock()
		return errStopped
	default:
	}
	if !s.mu.started {
		s.mu.queued = append(s.mu.queued, f)
		s.mu.Unlock()
		return nil
	}
	s.mu.Unlock()
	j := job{do: f, done: make(chan error, 1)}
	select {
	case s.jobs <- j:
		return <-j.done
	case <-s.stopped:
		return errStopped
	case <-cancel:
		return errCanceled
	}
}

// Close releases the resources of the Service. Call it after Run returns: while Run
// runs, Close returns an error and closes nothing.
func (s *Service) Close() error {
	if first, err := s.guard.Close(); !first || err != nil {
		return err
	}
	s.stopStopped()
	s.disconnectFromChannelChanges()
	return nil
}

// updateRequests adds requests for the channels with the added keys, and removes the
// requests for the channels with the removed keys. It returns query.ErrNotFound when a
// channel with an added key does not exist.
func (s *Service) updateRequests(
	ctx context.Context, added, removed []channel.Key,
) error {
	// A job that waits for Run returns no error to do, so a missing channel fails here.
	if err := s.cfg.Channel.NewRetrieve().
		Where(channel.MatchKeys(added...)).
		Exec(ctx, s.cfg.DB); err != nil {
		return err
	}
	err := s.do(ctx.Done(), func(ctx context.Context) error {
		return s.applyRequests(ctx, added, removed)
	})
	if errors.Is(err, errCanceled) {
		return context.Cause(ctx)
	}
	return err
}

// applyRequests adds a request for each virtual channel with an added key, and removes
// a request for each of the removed keys. It runs on the goroutine of Run, as
// applyChanges does, so no calculation change lands between its read and its requests.
func (s *Service) applyRequests(
	ctx context.Context,
	added, removed []channel.Key,
) error {
	var (
		channels []channel.Channel
		calcs    map[channel.Key]calculation.Calculation
	)
	if err := s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
		if err = s.cfg.Channel.NewRetrieve().
			Where(channel.MatchKeys(added...)).
			Entries(&channels).
			Exec(ctx, snap); err != nil {
			return err
		}
		calcs, err = s.cfg.Calculation.Outputs(
			ctx,
			snap,
			channel.VirtualKeys(channels)...,
		)
		return err
	}); err != nil {
		return err
	}
	running := s.state.graph.CalculatedKeys()
	for _, ch := range channels {
		if c, ok := calcs[ch.Key()]; ok {
			s.request(ctx, ch, c, 1)
		} else if ch.Virtual {
			// The request waits for a calculation to write the channel. Only a
			// virtual channel can be the output of a calculation.
			s.state.pending[ch.Key()]++
		}
	}
	// The removes come last, so a calculation that an added one reads keeps running.
	for _, k := range removed {
		if releaseUnheld(s.state.pending, k) || releaseUnheld(s.state.rejected, k) {
			continue
		}
		if _, err := s.state.graph.Remove(k); err != nil {
			return err
		}
	}
	if err := s.start(ctx, running); err != nil {
		return errors.Mark(err, errNotStarted)
	}
	if len(channels) > 0 {
		s.cfg.L.Debug(
			"calculation requests added",
			zap.Stringers("channels", channel.KeysFromChannels(channels)),
		)
	}
	if len(removed) > 0 {
		s.cfg.L.Debug(
			"calculation requests removed", zap.Stringers("channels", removed),
		)
	}
	return nil
}

func (s *Service) OpenRequestManager() *RequestManager {
	return &RequestManager{svc: s}
}

type RequestManager struct {
	svc      *Service
	currKeys channel.Keys
}

func (r *RequestManager) Set(ctx context.Context, keys channel.Keys) error {
	keys = keys.Unique()
	added, removed := lo.Difference(keys, r.currKeys)
	err := r.svc.updateRequests(ctx, added, removed)
	// The service holds the requests of a start that failed, so Close must release
	// them.
	if err == nil || errors.Is(err, errNotStarted) {
		r.currKeys = keys
	}
	return err
}

// Close removes the requests of the RequestManager.
func (r *RequestManager) Close() error {
	keys := r.currKeys
	if len(keys) == 0 {
		return nil
	}
	err := r.svc.do(nil, func(ctx context.Context) error {
		return r.svc.applyRequests(ctx, nil, keys)
	})
	// Run stopped each calculation when it returned.
	if errors.Is(err, errStopped) {
		return nil
	}
	return err
}
