// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package iterator

import (
	"context"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/compiler"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer/calculation/calculator"
	"github.com/synnaxlabs/synnax/pkg/service/framer/calculation/graph"
	"github.com/synnaxlabs/x/address"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/confluence/plumber"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// Config is the configuration for opening an Iterator.
type Config struct {
	// Keys are the keys of the channels to iterate over. At least one key must be
	// specified. An iterator cannot iterate over virtual channels or free channels, and
	// calls to Open or NewStream will return an error when attempting to iterate over
	// channels of these types.
	//
	// [REQUIRED]
	Keys channel.Keys `json:"keys"`
	// UntimedKeys are the keys among Keys whose samples the read needs with no time.
	// Each frame holds the time series of each other key's clock, for the same
	// alignments as the key's series, unless Keys holds the clock. A requested clock
	// sends each of its samples once, and they can come in another frame.
	//
	// [OPTIONAL]
	UntimedKeys channel.Keys `json:"untimed_keys"`
	// Bounds are the bounds of the time range to iterate over. This time range must be
	// valid i.e., the start value must be before or equal to the end value.
	//
	// [REQUIRED]
	Bounds telem.TimeRange `json:"bounds"`
	// ChunkSize sets the default number of samples to iterate over per-channel when
	// calling Next or Prev with AutoSpan.
	//
	// [OPTIONAL]
	ChunkSize int64 `json:"chunk_size"`
	// Reduction reduces the samples of each channel read. A stride keeps the samples
	// whose alignment is a multiple of its factor. A limit reduces each channel in
	// Bounds to about PointLimit points. Either way, every channel on one index keeps
	// the same alignments. Under a limit, Next and Prev with AutoSpan read every
	// remaining sample in their direction when the read runs calculations.
	//
	// [OPTIONAL]
	Reduction telem.Reduction `json:"reduction"`
}

func (c Config) distribution() framer.IteratorConfig {
	return framer.IteratorConfig{
		Keys:        c.Keys,
		Bounds:      c.Bounds,
		ChunkSize:   c.ChunkSize,
		Reduction:   c.Reduction,
		UntimedKeys: c.UntimedKeys,
	}
}

func (c Config) validate() error {
	v := validate.New("iterator.config")
	// A read without a reduction keeps every sample.
	if c.Reduction.Variant != nil {
		v.Exec(c.Reduction.Validate)
	}
	for _, key := range c.UntimedKeys {
		v.Ternaryf(
			"untimed_keys",
			!c.Keys.Contains(key),
			"channel %d is not requested",
			key,
		)
	}
	return v.Error()
}

// ServiceConfig is the configuration for opening the service layer frame Service.
type ServiceConfig struct {
	// Framer is the distribution layer frame service to extend.
	//
	// [REQUIRED]
	Framer *framer.Service
	// Channel is used to retrieve information about channels and to resolve channel
	// symbols for Arc expression compilation.
	//
	// [REQUIRED]
	Channel *channel.Service
	// Calculation holds the calculation of each calculated channel.
	//
	// [REQUIRED]
	Calculation *calculation.Service
	// DB holds the channels that iterators resolve.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Instrumentation is for logging, tracing, and metrics.
	//
	// [OPTIONAL] - defaults to noop instrumentation.
	alamos.Instrumentation
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (cfg ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	cfg.Instrumentation = override.Zero(cfg.Instrumentation, other.Instrumentation)
	cfg.Framer = override.Nil(cfg.Framer, other.Framer)
	cfg.Channel = override.Nil(cfg.Channel, other.Channel)
	cfg.Calculation = override.Nil(cfg.Calculation, other.Calculation)
	cfg.DB = override.Nil(cfg.DB, other.DB)
	return cfg
}

// Validate implements config.Config.
func (cfg ServiceConfig) Validate() error {
	v := validate.New("iterator")
	v.NotNil("framer", cfg.Framer)
	v.NotNil("channel", cfg.Channel)
	v.NotNil("calculation", cfg.Calculation)
	v.NotNil("db", cfg.DB)
	return v.Error()
}

// Service is the service layer entry point for using iterators to read historical
// telemetry.
type Service struct{ cfg ServiceConfig }

// NewService creates a new service using the provided configuration(s). Each subsequent
// configuration overrides the one in the previous configuration. If the configuration
// is invalid, NewService returns a nil service and a non-nil error.
func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{cfg: cfg}, nil
}

func (s *Service) NewStream(
	ctx context.Context,
	cfg Config,
) (_ StreamIterator, err error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	p := plumber.New()
	channels, err := s.retrieveChannels(ctx, cfg.Keys)
	if err != nil {
		return nil, err
	}
	if err = refuseVirtual(channels); err != nil {
		return nil, err
	}
	indexes := timeIndexes(cfg, channels)
	calcTransform, sizer, err := s.newCalculationTransform(ctx, &cfg, channels)
	if err != nil {
		return nil, err
	}
	if calcTransform != nil {
		// The pipeline closes the calculators once it owns them.
		defer func() {
			if err != nil {
				err = errors.Combine(err, calcTransform.close())
			}
		}()
	}
	var sizes map[channel.Key]uint32
	if sizer != nil {
		if sizes, err = sizer.resolve(ctx, cfg.Bounds); err != nil {
			return nil, err
		}
	}
	distCfg := cfg.distribution()
	if calcTransform != nil {
		// A calculation reads its inputs' indexes beside them and keeps the time its
		// outputs need, so storage sends no time of its own.
		distCfg.Keys = lo.Uniq(append(distCfg.Keys, indexes...))
		distCfg.UntimedKeys = distCfg.Keys
		// A calculation must see every sample its expression was written over. Fed a
		// strided or aggregated input, a stateful expression returns a different signal
		// rather than a reduced one, so the reduction stays above the calculation.
		distCfg.Reduction = telem.Reduction{}
	}
	dist, err := s.cfg.Framer.NewStreamIterator(ctx, distCfg)
	if err != nil {
		return nil, err
	}
	p.SetSegment("distribution", dist)
	var routeInletsTo, routeOutletFrom address.Address = "distribution", "distribution"
	if calcTransform != nil {
		routeInletsTo, routeOutletFrom = addCalculationSegments(
			p,
			cfg,
			calcTransform,
			sizer,
			sizes,
		)
	}
	return &plumber.Segment[Request, Response]{
		Pipeline:         p,
		RouteInletsTo:    []address.Address{routeInletsTo},
		RouteOutletsFrom: []address.Address{routeOutletFrom},
	}, nil
}

// timeIndexes returns the index of each stored channel in channels that a calculated
// read takes with its time, when cfg does not request the index.
func timeIndexes(cfg Config, channels []channel.Channel) channel.Keys {
	var indexes channel.Keys
	for _, ch := range channels {
		index := ch.Index()
		if index == 0 || ch.Virtual || cfg.UntimedKeys.Contains(ch.Key()) ||
			cfg.Keys.Contains(index) {
			continue
		}
		indexes = append(indexes, index)
	}
	return lo.Uniq(indexes)
}

// addCalculationSegments adds the calculation transform to p after the distribution
// iterator, followed by a downsampler when cfg strides and a reducer when sizer is not
// nil. It returns the addresses that requests enter and responses leave.
func addCalculationSegments(
	p *plumber.Pipeline,
	cfg Config,
	calcTransform *calculationTransform,
	sizer *groupSizer,
	sizes map[channel.Key]uint32,
) (routeInletsTo, routeOutletFrom address.Address) {
	routeInletsTo, routeOutletFrom = "distribution", "distribution"
	p.SetSegment(
		"calculation",
		calcTransform,
		confluence.DeferErr(calcTransform.close),
	)
	p.MustConnect[Response](routeOutletFrom, "calculation", 25)
	routeOutletFrom = "calculation"
	if stride, ok := cfg.Reduction.Variant.(telem.StrideReduction); ok &&
		stride.Factor > 1 {
		p.SetSegment("downsampler", newDownsampler(stride.Factor))
		p.MustConnect[Response](routeOutletFrom, "downsampler", 25)
		routeOutletFrom = "downsampler"
	}
	if sizer != nil {
		r := newReducer(sizer.limit.Aggregation, sizes)
		p.SetSegment("reducer", r)
		p.MustConnect[Response](routeOutletFrom, "reducer", 25)
		routeOutletFrom = "reducer"
		p.SetSegment("planner", newRequestPlanner(sizer, r))
		p.MustConnect[Request]("planner", routeInletsTo, 1)
		routeInletsTo = "planner"
	}
	return routeInletsTo, routeOutletFrom
}

// Open opens an Iterator over the channels in cfg. The caller must close it. The
// Iterator stops when ctx ends, so ctx must outlive every use of it.
func (s *Service) Open(ctx context.Context, cfg Config) (*Iterator, error) {
	stream, err := s.NewStream(ctx, cfg)
	if err != nil {
		return nil, err
	}
	sCtx, cancel := signal.WithCancel(
		ctx,
		signal.WithInstrumentation(s.cfg.Instrumentation),
	)
	req := confluence.NewStream[Request]()
	// One slot lets the stream read its next chunk while the caller takes the last.
	res := confluence.NewStream[Response](1)
	stream.InFrom(req)
	stream.OutTo(res)
	stream.Flow(
		sCtx,
		confluence.CloseOutputInletsOnExit(),
		confluence.CancelOnFail(),
	)
	return &Iterator{pipeline: framer.IteratorPipeline{
		Requests:  req,
		Responses: res,
		Shutdown:  cancel,
		WaitGroup: sCtx,
	}}, nil
}

// newCalculationTransform returns a transform that runs the calculations cfg requests,
// whose channels are channels, and rewrites cfg.Keys to the concrete channels those
// calculations read. When cfg aggregates, it also returns the group sizer for the
// transform's output. It returns nil for both when cfg requests no calculated channels.
// It fails when a calculation of cfg reads a leased virtual channel.
func (s *Service) newCalculationTransform(
	ctx context.Context,
	cfg *Config,
	channels []channel.Channel,
) (*calculationTransform, *groupSizer, error) {
	originalKeys := slices.Clone(cfg.Keys)
	channels, calcs, err := s.retrieveCalculations(ctx, cfg.Keys, channels)
	if err != nil || len(calcs) == 0 {
		return nil, nil, err
	}
	calcGraph, err := s.newCalculationGraph(ctx, channels, calcs)
	if err != nil {
		return nil, nil, err
	}
	// Get topologically sorted modules
	modules := calcGraph.CalculateFlat()
	// If no calculated channels, no transform needed
	if len(modules) == 0 {
		return nil, nil, nil
	}
	concreteBaseKeys := calcGraph.ConcreteBaseKeys()
	// Fetch concrete base channel metadata to get their indices
	var concreteBaseChannels []channel.Channel
	if len(concreteBaseKeys) > 0 {
		if concreteBaseChannels, err = s.retrieveChannels(
			ctx,
			concreteBaseKeys.Slice(),
		); err != nil {
			return nil, nil, err
		}
		if err = refuseVirtual(concreteBaseChannels); err != nil {
			return nil, nil, err
		}
	}
	cfg.Keys = concreteKeys(
		cfg.Keys,
		calcGraph.CalculatedKeys(),
		concreteBaseKeys,
		concreteBaseChannels,
	)
	var sizer *groupSizer
	if limit, ok := cfg.Reduction.Variant.(telem.LimitReduction); ok {
		if sizer, err = s.newGroupSizer(
			limit,
			channels,
			concreteBaseChannels,
			calcGraph,
		); err != nil {
			return nil, nil, err
		}
	}
	// Calculators hold resources until they close, so they open after every other step
	// that can fail.
	transform, err := openCalculationTransform(
		ctx,
		originalKeys,
		cfg.UntimedKeys,
		modules,
	)
	if err != nil {
		return nil, nil, err
	}
	return transform, sizer, nil
}

// retrieveChannels returns the channels with keys.
func (s *Service) retrieveChannels(
	ctx context.Context,
	keys []channel.Key,
) ([]channel.Channel, error) {
	var channels []channel.Channel
	if err := s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		return s.cfg.Channel.NewRetrieve().
			Where(channel.MatchKeys(keys...)).
			Entries(&channels).
			Exec(ctx, snap)
	}); err != nil {
		return nil, err
	}
	return channels, nil
}

// refuseVirtual returns an error for the first leased virtual channel of channels. Such
// a channel has no storage to read.
func refuseVirtual(channels []channel.Channel) error {
	for _, ch := range channels {
		if ch.Distribution().LeasedVirtual() {
			return distchannel.Error{Key: ch.Key(), Err: errors.Wrap(
				query.ErrUnsupported,
				"cannot open iterator on virtual channel",
			)}
		}
	}
	return nil
}

// retrieveCalculations returns channels, the stored channels of keys, with the
// calculated channels that write their free indexes added, since a free index has no
// calculation of its own. It also returns the calculations that write any of those
// channels, by output.
func (s *Service) retrieveCalculations(
	ctx context.Context,
	keys []channel.Key,
	channels []channel.Channel,
) ([]channel.Channel, map[channel.Key]calculation.Calculation, error) {
	freeIndexes := lo.FilterMap(
		channels,
		func(ch channel.Channel, _ int) (channel.Key, bool) {
			return ch.Key(), ch.IsIndex && ch.Key().Free()
		},
	)
	if len(freeIndexes) == 0 {
		calcs, err := s.cfg.Calculation.Outputs(ctx, s.cfg.DB, keys...)
		return channels, calcs, err
	}
	var (
		indexed []channel.Channel
		calcs   map[channel.Key]calculation.Calculation
	)
	if err := s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
		if err = s.cfg.Channel.NewRetrieve().
			Where(s.cfg.Channel.MatchIndexes(freeIndexes...)).
			Entries(&indexed).
			Exec(ctx, snap); err != nil {
			return err
		}
		calcs, err = s.cfg.Calculation.Outputs(
			ctx,
			snap,
			channel.KeysFromChannels(slices.Concat(channels, indexed))...,
		)
		return err
	}); err != nil {
		return nil, nil, err
	}
	for _, ch := range indexed {
		if _, ok := calcs[ch.Key()]; ok {
			channels = append(channels, ch)
		}
	}
	return channels, calcs, nil
}

// newCalculationGraph returns a graph that holds the channels that calcs write in
// channels, and their dependencies.
func (s *Service) newCalculationGraph(
	ctx context.Context,
	channels []channel.Channel,
	calcs map[channel.Key]calculation.Calculation,
) (*graph.Graph, error) {
	calcGraph, err := graph.New(graph.Config{
		Instrumentation: s.cfg.Child("calculation.graph"),
		Channel:         s.cfg.Channel,
		Calculation:     s.cfg.Calculation,
		DB:              s.cfg.DB,
	})
	if err != nil {
		return nil, err
	}
	for _, ch := range channels {
		if c, ok := calcs[ch.Key()]; ok {
			if err = calcGraph.Add(ctx, ch, c); err != nil {
				return nil, err
			}
		}
	}
	return calcGraph, nil
}

// concreteKeys returns keys with the concrete base keys and the indexes of the
// concrete base channels added, and every calculated or free key removed.
func concreteKeys(
	keys []channel.Key,
	calculatedKeys set.Set[channel.Key],
	concreteBaseKeys set.Set[channel.Key],
	concreteBaseChannels []channel.Channel,
) []channel.Key {
	keys = lo.Uniq(append(keys, concreteBaseKeys.Slice()...))
	keys = lo.Uniq(append(keys, lo.FilterMap(
		concreteBaseChannels,
		func(item channel.Channel, _ int) (channel.Key, bool) {
			return item.Index(), !item.Virtual
		},
	)...))
	return lo.Filter(keys, func(item channel.Key, _ int) bool {
		return !calculatedKeys.Contains(item) && !item.Free()
	})
}

// openCalculationTransform opens a calculator for each of modules and returns the
// transform that runs them. originalKeys are the keys that the caller requested, and
// untimed the ones among them that it reads with no time.
func openCalculationTransform(
	ctx context.Context,
	originalKeys []channel.Key,
	untimed []channel.Key,
	modules []compiler.Module,
) (*calculationTransform, error) {
	transform := newCalculationTransform(
		originalKeys,
		untimed,
		make([]*calculator.Calculator, 0, len(modules)),
	)
	for _, mod := range modules {
		calc, err := calculator.Open(ctx, calculator.Config{Module: mod})
		if err != nil {
			return nil, errors.Combine(err, transform.close())
		}
		transform.calculators = append(transform.calculators, calc)
	}
	return transform, nil
}

// newGroupSizer returns a group sizer for the requested channels. A concrete channel
// follows its own index. A calculated channel and its index follow the indexes of the
// concrete channels the calculation reads.
func (s *Service) newGroupSizer(
	limit telem.LimitReduction,
	requested []channel.Channel,
	bases []channel.Channel,
	calcGraph *graph.Graph,
) (*groupSizer, error) {
	baseIndexes := make(map[channel.Key]channel.Key, len(bases))
	for _, ch := range bases {
		if !ch.Virtual {
			baseIndexes[ch.Key()] = ch.Index()
		}
	}
	indexes := make(map[channel.Key][]channel.Key, len(requested))
	for _, ch := range requested {
		if !calcGraph.Contains(ch.Key()) {
			if !ch.Virtual {
				indexes[ch.Key()] = []channel.Key{ch.Index()}
				indexes[ch.Index()] = []channel.Key{ch.Index()}
			}
			continue
		}
		baseKeys, err := calcGraph.BaseKeys(ch.Key())
		if err != nil {
			return nil, err
		}
		var calcIndexes []channel.Key
		for key := range baseKeys {
			if idx, ok := baseIndexes[key]; ok {
				calcIndexes = append(calcIndexes, idx)
			}
		}
		indexes[ch.Key()] = calcIndexes
		indexes[ch.Index()] = calcIndexes
	}
	return &groupSizer{
		framer:  s.cfg.Framer,
		limit:   limit,
		indexes: indexes,
	}, nil
}
