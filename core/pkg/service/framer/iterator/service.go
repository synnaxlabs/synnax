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
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/iterator"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/compiler"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer/calculation/graph"
	"github.com/synnaxlabs/x/address"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/confluence/plumber"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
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
	// ChunkSize sets the most samples of each channel that a Next or Prev with AutoSpan
	// reads. A read of many channels reads fewer, so that a response stays small. Prev
	// reads back until each calculated channel has ChunkSize samples, or no older one
	// exists. Each channel then keeps a position of its own until a seek or SetBounds.
	//
	// [OPTIONAL]
	ChunkSize int64 `json:"chunk_size"`
	// Reduction reduces the samples of each channel read. A stride keeps the samples
	// whose alignment is a multiple of its factor. Of a calculation on a clock of its
	// own, it keeps the first sample of the read and each factor-th one after it. A
	// stride above 1 fails at stored video, whose frames need the ones before them. A
	// limit reduces each channel in Bounds to about PointLimit points. Either way,
	// every channel on one clock keeps the same alignments. Under a limit, Next and
	// Prev with AutoSpan read every remaining sample in their direction when the read
	// runs calculations.
	//
	// [OPTIONAL]
	Reduction telem.Reduction `json:"reduction"`
	// Contiguous gives the samples of a calculation on a clock of its own alignments
	// that rise by one, so that a series holds many of them. They pair the series of
	// one frame with their times, and are not those of a live stream or of another
	// read. A read with a limit ignores it.
	//
	// [OPTIONAL] - Defaults to false, for a series for each stretch of samples whose
	// alignments rise by one.
	Contiguous bool `json:"contiguous"`
	// Units is the unit that the read gives each channel in.
	//
	// [OPTIONAL] - Defaults to the unit that each channel has at the open.
	Units framer.UnitSelection `json:"units"`
}

func (c Config) distribution() framer.IteratorConfig {
	return framer.IteratorConfig{
		Keys:        c.Keys,
		Bounds:      c.Bounds,
		ChunkSize:   c.ChunkSize,
		Reduction:   c.Reduction,
		UntimedKeys: c.UntimedKeys,
		Units:       c.Units,
	}
}

func (c Config) validate() error {
	v := validate.New()
	// A read without a reduction keeps every sample.
	if c.Reduction.Variant != nil {
		v.Exec(c.Reduction.Validate)
	}
	v.Exec(c.Units.Validate)
	if len(c.UntimedKeys) == 0 {
		return v.Error()
	}
	read := set.New(c.Keys...)
	for _, key := range c.UntimedKeys {
		v.Ternaryf(
			"untimed_keys",
			!read.Contains(key),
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
	v := validate.New()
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

func (s *Service) NewStream(ctx context.Context, cfg Config) (StreamIterator, error) {
	stream, _, err := s.newStream(ctx, cfg)
	return stream, err
}

// newStream returns the stream of cfg and the pacer in it, which is nil when cfg
// requests no calculated channels.
func (s *Service) newStream(
	ctx context.Context,
	cfg Config,
) (StreamIterator, *pacer, error) {
	if err := cfg.validate(); err != nil {
		return nil, nil, err
	}
	p := plumber.New()
	channels, err := s.retrieveChannels(ctx, cfg.Keys)
	if err != nil {
		return nil, nil, err
	}
	if err = refuseVirtual(channels); err != nil {
		return nil, nil, err
	}
	calcs, sizer, sizes, err := s.openCalculated(ctx, cfg, channels)
	if err != nil {
		return nil, nil, err
	}
	if calcs == nil {
		dist, err := s.cfg.Framer.NewStreamIterator(ctx, cfg.distribution())
		if err != nil {
			return nil, nil, err
		}
		p.SetSegment("distribution", dist)
		return &plumber.Segment[Request, Response]{
			Pipeline:         p,
			RouteInletsTo:    []address.Address{"distribution"},
			RouteOutletsFrom: []address.Address{"distribution"},
		}, nil, nil
	}
	routeInletsTo, routeOutletFrom := addCalculationSegments(
		p,
		cfg,
		calcs,
		sizer,
		sizes,
	)
	return &plumber.Segment[Request, Response]{
		Pipeline:         p,
		RouteInletsTo:    []address.Address{routeInletsTo},
		RouteOutletsFrom: []address.Address{routeOutletFrom},
	}, calcs, nil
}

// addCalculationSegments adds calcs to p, followed by a reducer when sizer is not nil,
// or else by the exit, and then by a downsampler when cfg strides. It returns the
// addresses that requests enter and responses leave.
func addCalculationSegments(
	p *plumber.Pipeline,
	cfg Config,
	calcs *pacer,
	sizer *groupSizer,
	sizes groupSizes,
) (routeInletsTo, routeOutletFrom address.Address) {
	routeInletsTo = "calculation"
	p.SetSegment(routeInletsTo, calcs)
	if sizer != nil {
		r := newReducer(sizer, sizes, calcs.numbering)
		p.SetSegment("reducer", r)
		p.MustConnect[paced](routeInletsTo, "reducer", 25)
		p.SetSegment("planner", newRequestPlanner(sizer, r))
		p.MustConnect[Request]("planner", routeInletsTo, 1)
		return "planner", "reducer"
	}
	routeOutletFrom = "exit"
	p.SetSegment(routeOutletFrom, newExit(cfg.Contiguous))
	p.MustConnect[paced](routeInletsTo, routeOutletFrom, 1)
	if stride, ok := cfg.Reduction.Variant.(telem.StrideReduction); ok &&
		stride.Factor > 1 {
		p.SetSegment("downsampler", newDownsampler(stride.Factor))
		p.MustConnect[Response](routeOutletFrom, "downsampler", 25)
		routeOutletFrom = "downsampler"
	}
	return routeInletsTo, routeOutletFrom
}

// Open opens an Iterator over the channels in cfg. The caller must close it. The
// Iterator stops when ctx ends, so ctx must outlive every use of it.
func (s *Service) Open(ctx context.Context, cfg Config) (*Iterator, error) {
	stream, calcs, err := s.newStream(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return &Iterator{
		Iterator: iterator.New(ctx, stream, s.cfg.Instrumentation),
		calcs:    calcs,
	}, nil
}

// openCalculated returns a pacer that runs the calculations that cfg requests, whose
// channels are channels, beside a read of the stored channels that cfg requests. When
// cfg aggregates, it also returns the group sizer for the pacer's output and the group
// size of each channel. It returns nil for all three when cfg requests no calculated
// channels. It fails when a calculation of cfg reads a leased virtual channel.
func (s *Service) openCalculated(
	ctx context.Context,
	cfg Config,
	channels []channel.Channel,
) (*pacer, *groupSizer, groupSizes, error) {
	byOutput, err := s.cfg.Calculation.Outputs(
		ctx,
		s.cfg.DB,
		channel.VirtualKeys(channels)...,
	)
	if err != nil || len(byOutput) == 0 {
		return nil, nil, groupSizes{}, err
	}
	calcGraph, err := s.newCalculationGraph(ctx, channels, byOutput)
	if err != nil {
		return nil, nil, groupSizes{}, err
	}
	modules := calcGraph.CalculateFlat()
	if len(modules) == 0 {
		return nil, nil, groupSizes{}, nil
	}
	bases, err := s.retrieveBases(ctx, calcGraph)
	if err != nil {
		return nil, nil, groupSizes{}, err
	}
	sizer, sizes, err := s.sizeGroups(ctx, cfg, channels, bases, calcGraph, modules)
	if err != nil {
		return nil, nil, groupSizes{}, err
	}
	keep, storedCfg := splitStored(cfg, calcGraph.CalculatedKeys())
	storedTimes := lo.FilterMap(channels, func(
		ch channel.Channel,
		_ int,
	) (channel.Key, bool) {
		return ch.Key(), ch.DataType == telem.TimestampT && !keep.Contains(ch.Key())
	})
	inputUnits, err := s.newInputUnits(ctx, modules)
	if err != nil {
		return nil, nil, groupSizes{}, err
	}
	outputUnits, err := s.cfg.Framer.NewUnitReader(ctx, cfg.Units, keep.Slice())
	if err != nil {
		return nil, nil, groupSizes{}, err
	}
	pc, err := openPacer(ctx, pacerConfig{
		framer:      s.cfg.Framer,
		modules:     modules,
		bases:       sortedBases(calcGraph, bases),
		keep:        keep,
		untimed:     set.New(cfg.UntimedKeys...),
		storedTimes: storedTimes,
		inputUnits:  inputUnits,
		outputUnits: outputUnits,
		bounds:      cfg.Bounds,
		chunkSize:   cfg.ChunkSize,
	})
	if err != nil {
		return nil, nil, groupSizes{}, err
	}
	// The stored read opens last, since nothing closes it before the pacer flows.
	if len(storedCfg.Keys) > 0 {
		if pc.stored, err = s.cfg.Framer.NewStreamIterator(ctx, storedCfg); err != nil {
			return nil, nil, groupSizes{}, errors.Combine(err, pc.close(ctx))
		}
	}
	return pc, sizer, sizes, nil
}

// newInputUnits returns the reader of the inputs of each of modules, in the units that
// the module takes them in. Modules that agree on the unit of each channel share one
// reader.
func (s *Service) newInputUnits(
	ctx context.Context,
	modules []compiler.Module,
) ([]*framer.UnitReader, error) {
	type group struct {
		units map[channel.Key]uint16
		reads set.Set[channel.Key]
	}
	var (
		groups  []group
		groupOf = make([]int, len(modules))
	)
	for i, m := range modules {
		units, reads := m.Dependencies.Units, m.Dependencies.Reads
		groupOf[i] = slices.IndexFunc(groups, func(g group) bool {
			for key := range reads {
				if g.reads.Contains(key) && g.units[key] != units[key] {
					return false
				}
			}
			return true
		})
		if groupOf[i] < 0 {
			groupOf[i] = len(groups)
			groups = append(groups, group{
				units: make(map[channel.Key]uint16, len(units)),
				reads: make(set.Set[channel.Key], len(reads)),
			})
		}
		g := groups[groupOf[i]]
		for key := range reads {
			g.reads.Add(key)
			if unit, ok := units[key]; ok {
				g.units[key] = unit
			}
		}
	}
	readers := make([]*framer.UnitReader, len(groups))
	for i, g := range groups {
		var err error
		if readers[i], err = s.cfg.Framer.NewUnitReader(
			ctx, framer.UnitSelection{Keys: g.units}, g.reads.Slice(),
		); err != nil {
			return nil, err
		}
	}
	return lo.Map(groupOf, func(g, _ int) *framer.UnitReader { return readers[g] }), nil
}

// retrieveBases returns the stored channels at the end of the chains of calcGraph. It
// fails when one of them is a leased virtual channel.
func (s *Service) retrieveBases(
	ctx context.Context,
	calcGraph *graph.Graph,
) ([]channel.Channel, error) {
	var bases []channel.Channel
	if keys := calcGraph.ConcreteBaseKeys(); len(keys) > 0 {
		var err error
		if bases, err = s.retrieveChannels(ctx, keys.Slice()); err != nil {
			return nil, err
		}
	}
	if err := refuseVirtual(bases); err != nil {
		return nil, err
	}
	return bases, nil
}

// sizeGroups returns the group sizer for the output of modules and the group size of
// each of channels in the bounds of cfg. It returns zero values when cfg does not
// aggregate to a limit.
func (s *Service) sizeGroups(
	ctx context.Context,
	cfg Config,
	channels, bases []channel.Channel,
	calcGraph *graph.Graph,
	modules []compiler.Module,
) (*groupSizer, groupSizes, error) {
	limit, ok := cfg.Reduction.Variant.(telem.LimitReduction)
	if !ok {
		return nil, groupSizes{}, nil
	}
	sizer, err := s.newGroupSizer(limit, channels, bases, calcGraph, modules)
	if err != nil {
		return nil, groupSizes{}, err
	}
	sizes, err := sizer.resolve(ctx, cfg.Bounds)
	if err != nil {
		return nil, groupSizes{}, err
	}
	return sizer, sizes, nil
}

// sortedBases returns a function that gives the channels of bases that the calculation
// of a key reads, in key order, so the clocks of each read step in the same order.
func sortedBases(
	calcGraph *graph.Graph,
	bases []channel.Channel,
) func(channel.Key) ([]channel.Channel, error) {
	byKey := make(map[channel.Key]channel.Channel, len(bases))
	for _, ch := range bases {
		byKey[ch.Key()] = ch
	}
	return func(key channel.Key) ([]channel.Channel, error) {
		keys, err := calcGraph.BaseKeys(key)
		if err != nil {
			return nil, err
		}
		sorted := keys.Slice()
		slices.Sort(sorted)
		out := make([]channel.Channel, 0, len(sorted))
		for _, k := range sorted {
			out = append(out, byKey[k])
		}
		return out, nil
	}
}

// splitStored returns the channels of cfg that the pacer keeps: the calculated ones and
// the free ones. It also returns the config of the stored read of the rest, with no
// reduction.
func splitStored(
	cfg Config,
	calculated set.Set[channel.Key],
) (set.Set[channel.Key], framer.IteratorConfig) {
	keep := make(set.Set[channel.Key])
	stored := cfg.distribution()
	stored.Keys, stored.UntimedKeys, stored.Reduction = nil, nil, telem.Reduction{}
	for _, key := range cfg.Keys {
		if calculated.Contains(key) || key.Free() {
			keep.Add(key)
		} else {
			stored.Keys = append(stored.Keys, key)
		}
	}
	for _, key := range cfg.UntimedKeys {
		if !keep.Contains(key) {
			stored.UntimedKeys = append(stored.UntimedKeys, key)
		}
	}
	return keep, stored
}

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
			if err := calcGraph.Add(ctx, ch, c); err != nil {
				return nil, err
			}
		}
	}
	return calcGraph, nil
}

// newGroupSizer returns a group sizer for the requested channels. A concrete channel
// follows itself. A calculated channel follows the concrete channel at the end of its
// chain of primary inputs. A calculated channel whose chain ends at a calculation with
// no primary follows every concrete channel under that calculation. modules holds the
// calculations of the read.
func (s *Service) newGroupSizer(
	limit telem.LimitReduction,
	requested []channel.Channel,
	bases []channel.Channel,
	calcGraph *graph.Graph,
	modules []compiler.Module,
) (*groupSizer, error) {
	byOutput := lo.KeyBy(modules, func(m compiler.Module) channel.Key {
		return m.Channel.Key()
	})
	stored := make(set.Set[channel.Key], len(bases))
	for _, ch := range bases {
		if !ch.Virtual {
			stored.Add(ch.Key())
		}
	}
	sources := make(map[channel.Key]channel.Keys, len(requested))
	for _, ch := range requested {
		if !calcGraph.Contains(ch.Key()) {
			if !ch.Virtual {
				sources[ch.Key()] = channel.Keys{ch.Key()}
			}
			continue
		}
		source := ch.Key()
		for byOutput[source].Primary != 0 {
			source = byOutput[source].Primary
		}
		if stored.Contains(source) {
			sources[ch.Key()] = channel.Keys{source}
			continue
		}
		baseKeys, err := calcGraph.BaseKeys(source)
		if err != nil {
			return nil, err
		}
		sources[ch.Key()] = lo.Filter(
			baseKeys.Slice(),
			func(key channel.Key, _ int) bool { return stored.Contains(key) },
		)
	}
	return &groupSizer{
		framer:  s.cfg.Framer,
		limit:   limit,
		sources: sources,
	}, nil
}
