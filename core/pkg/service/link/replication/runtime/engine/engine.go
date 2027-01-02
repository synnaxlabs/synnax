// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package engine sends the stored and live samples of channels of this Core, or values
// of groups of them, to their copies on another Core.
package engine

import (
	"context"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/framer/late"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/writer"
	"github.com/synnaxlabs/x/breaker"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// ErrRefused is returned when the other Core refuses samples at a time for which it
// says that it holds none.
var ErrRefused = errors.New("the other Core refused samples that it does not hold")

// Remote calls the other Core.
type Remote interface {
	// Stream opens the stream route at path, with messages that codec encodes.
	Stream(
		ctx context.Context,
		path string,
		codec http.Codec,
	) (freighter.ClientStream[writer.Request, writer.Response], error)
	// TimesWithData returns the parts of tr for which the other Core stores samples of
	// its channel with key.
	TimesWithData(
		ctx context.Context, key channel.Key, tr telem.TimeRange,
	) ([]telem.TimeRange, error)
	// DeleteTimeRange deletes the samples in tr of the channels of the other Core with
	// keys.
	DeleteTimeRange(ctx context.Context, keys channel.Keys, tr telem.TimeRange) error
}

// Copy is the channel on another Core that gets the samples of a channel here, or one
// value, or a minimum and a maximum, of each slot of time.
type Copy struct {
	writer.Copy
	// Aggregation is what the copy holds of each slot when Slot is not zero. The first
	// sample of a slot goes out at once, and any other value once the slot ended.
	Aggregation telem.Aggregation
	// Since is the start of a slot from which on the Engine keeps a copy with a Slot
	// exact: it deletes what the copy holds of a slot whose samples changed here, and
	// sends its value again. Before it, nobody asked to replace what the copy holds. A
	// slot of which it holds nothing gets its value, and any other slot the late
	// samples as they are.
	Since telem.TimeStamp
	// Replaced is true for a copy that can hold other samples than it gets now, such as
	// fewer of them, or averages. The Engine deletes what such a copy holds at the
	// times that it sends, while Config.Asked holds its channel.
	Replaced bool
	// Waits is true for a copy that takes no samples yet. The Engine sends it nothing,
	// and keeps what it owes for a later Engine.
	Waits bool
}

// HoldsSamples returns true when the copy gets samples as they are, so an Engine sends
// them live.
func (c Copy) HoldsSamples() bool {
	return c.Slot == 0 || c.Aggregation == telem.AggregationDecimate
}

// Config is the configuration of an Engine.
type Config struct {
	alamos.Instrumentation
	// Remote calls the other Core.
	//
	// [REQUIRED]
	Remote Remote
	// Dialed holds an open stream for the first writer of live samples.
	//
	// [OPTIONAL]
	Dialed *writer.Dialed
	// Framer reads the samples of this Core.
	//
	// [REQUIRED]
	Framer *framer.Service
	// Channel tells which times of a channel this Core stores.
	//
	// [REQUIRED]
	Channel *channel.Service
	// Fills holds the late spans that the other Core does not have yet. It must be
	// started and track the channels of Copies. The Engine keeps the spans of every
	// other channel.
	//
	// [REQUIRED]
	Fills *late.Fills
	// Deletes holds what left this Core and what no Engine has handled yet.
	//
	// [REQUIRED]
	Deletes *Deletes
	// Asked holds the channels whose copies of every sample lose what they hold where
	// the Engine sends late samples. The Engine only fills the others.
	//
	// [REQUIRED]
	Asked *Asked
	// AskFirst holds the times at which the Engine asks what the other Core holds
	// before it sends late samples to a copy of every sample. At other times it asks
	// only for a copy that it replaces, or once that Core refused the samples.
	//
	// [REQUIRED]
	AskFirst *AskFirst
	// Crosses returns those of keys, channels here, whose copies must lose what is
	// deleted here. The Engine calls it right before each delete on the other Core. For
	// the other channels it only looks again for what this Core stores after a delete.
	//
	// [REQUIRED]
	Crosses func(ctx context.Context, keys channel.Keys) (channel.Keys, error)
	// Copies returns the copy of each channel here that the other Core holds now. The
	// Engine calls it for each attempt, and copies nothing while it returns none.
	//
	// [REQUIRED]
	Copies func(context.Context) (map[channel.Key]Copy, error)
	// GiveUnits is writer.Config.GiveUnits. The writers of the Engine can call it at
	// the same time.
	//
	// [REQUIRED]
	GiveUnits func(context.Context, map[channel.Key]uint16) error
	// Positions holds, for each channel here, the time before which the other Core has
	// each sample that Fills does not hold. It must hold each channel of Copies, and no
	// time before Start.
	//
	// [REQUIRED]
	Positions map[channel.Key]telem.TimeStamp
	// Start is the time before which the Engine copies no sample.
	//
	// [OPTIONAL]
	Start telem.TimeStamp
	// Name is the name that the other Core shows for the writers of the Engine.
	//
	// [REQUIRED]
	Name string
	// Retry is the wait after a failed attempt.
	//
	// [OPTIONAL]
	Retry breaker.Config
	// Woken returns a channel that closes once a new attempt can help, as when the link
	// came up. That ends the wait after a failed attempt, and the next one is short
	// again.
	//
	// [OPTIONAL] - Defaults to a channel that never closes.
	Woken func() <-chan struct{}
	// MaxLag is how long a live sample may wait for the line. Above it, only the newest
	// ones go on, and the others become late spans.
	//
	// [OPTIONAL] - Defaults to 2 s.
	MaxLag telem.TimeSpan
	// CommitInterval is the time between two commits on the other Core. That Core syncs
	// a file for each channel in a commit, and the live samples wait meanwhile. After a
	// cut, the samples since the last commit go again.
	//
	// [OPTIONAL] - Defaults to 5 s.
	CommitInterval telem.TimeSpan
	// ScanInterval is the time between two searches for samples that this Core stored
	// but did not stream. It must be above MaxLag.
	//
	// [OPTIONAL] - Defaults to 5 s.
	ScanInterval telem.TimeSpan
	// QuietTime is how long a channel stores nothing before the value of its last slot
	// goes out, or the length of the slot when that is longer.
	//
	// [OPTIONAL] - Defaults to 1 min.
	QuietTime telem.TimeSpan
}

var (
	_ config.Config[Config] = Config{}
	// DefaultConfig is the default configuration of an Engine.
	DefaultConfig = Config{
		MaxLag:         2 * telem.Second,
		CommitInterval: 5 * telem.Second,
		ScanInterval:   5 * telem.Second,
		QuietTime:      telem.Minute,
		Woken:          func() <-chan struct{} { return nil },
		Retry: breaker.Config{
			BaseInterval: 500 * time.Millisecond,
			MaxInterval:  10 * time.Second,
			Scale:        2,
			MaxRetries:   breaker.InfiniteRetries,
		},
	}
)

// Override implements config.Config.
func (c Config) Override(other Config) Config {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.Remote = override.Nil(c.Remote, other.Remote)
	c.Dialed = override.Nil(c.Dialed, other.Dialed)
	c.Framer = override.Nil(c.Framer, other.Framer)
	c.Channel = override.Nil(c.Channel, other.Channel)
	c.Fills = override.Nil(c.Fills, other.Fills)
	c.Deletes = override.Nil(c.Deletes, other.Deletes)
	c.Asked = override.Nil(c.Asked, other.Asked)
	c.AskFirst = override.Nil(c.AskFirst, other.AskFirst)
	c.Crosses = override.Nil(c.Crosses, other.Crosses)
	c.Copies = override.Nil(c.Copies, other.Copies)
	c.GiveUnits = override.Nil(c.GiveUnits, other.GiveUnits)
	c.Positions = override.Nil(c.Positions, other.Positions)
	c.Start = override.Numeric(c.Start, other.Start)
	c.Name = override.String(c.Name, other.Name)
	c.Woken = override.Nil(c.Woken, other.Woken)
	c.MaxLag = override.Numeric(c.MaxLag, other.MaxLag)
	c.CommitInterval = override.Numeric(c.CommitInterval, other.CommitInterval)
	c.ScanInterval = override.Numeric(c.ScanInterval, other.ScanInterval)
	c.QuietTime = override.Numeric(c.QuietTime, other.QuietTime)
	c.Retry = c.Retry.Override(other.Retry)
	return c
}

// Validate implements config.Config.
func (c Config) Validate() error {
	v := validate.New()
	v.NotNil("remote", c.Remote)
	v.NotNil("framer", c.Framer)
	v.NotNil("channel", c.Channel)
	v.NotNil("fills", c.Fills)
	v.NotNil("deletes", c.Deletes)
	v.NotNil("asked", c.Asked)
	v.NotNil("ask_first", c.AskFirst)
	v.NotNil("crosses", c.Crosses)
	v.NotNil("copies", c.Copies)
	v.NotNil("give_units", c.GiveUnits)
	v.NotEmptyString("name", c.Name)
	v.Ternary(
		"scan_interval", c.ScanInterval <= c.MaxLag, "must be above the longest lag",
	)
	return v.Error()
}

// State is what an Engine has done so far.
type State struct {
	// Positions is Config.Positions as of now.
	Positions map[channel.Key]telem.TimeStamp
	// Counted is true while an attempt works that has found each sample from before its
	// start that the other Core does not have. Positions and Config.Fills then show it.
	Counted bool
	// Dropped is the last time at which the line was too slow for the live samples.
	Dropped telem.TimeStamp
	// Refused is the last time at which another writer had control of a copy.
	Refused telem.TimeStamp
	// Unsaved is the last time at which the disk of the other Core was full.
	Unsaved telem.TimeStamp
	// Err is why samples wait for a writer on the other Core that holds their time.
	// When none do, it is why the last attempt failed, until an attempt stored samples,
	// or found that the other Core has every one.
	Err error
}

// Engine copies samples to another Core.
type Engine struct {
	cfg Config
	// mu guards the fields below.
	mu sync.Mutex
	// state is what State returns.
	state State
	// taken holds the late spans that no sender of the attempt took yet.
	taken []late.Taken
	// uncounted is how many senders of the attempt have not found each sample from
	// before its start.
	uncounted int
	// blocked says for each sender why its samples wait for a writer on the other
	// Core.
	blocked map[string]error
}

// New returns an Engine that copies nothing until Run.
func New(cfgs ...Config) (*Engine, error) {
	cfg, err := config.New(DefaultConfig, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Engine{
		cfg:     cfg,
		state:   State{Positions: maps.Clone(cfg.Positions)},
		blocked: make(map[string]error),
	}, nil
}

// State returns what the Engine has done so far. A caller that also saves Config.Fills
// must read them after State, so that they hold each span before the positions.
func (e *Engine) State() State {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := e.state
	s.Positions = maps.Clone(s.Positions)
	if len(e.blocked) > 0 {
		s.Err = e.blocked[slices.Min(lo.Keys(e.blocked))]
	}
	return s
}

func (e *Engine) update(fn func(s *State)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	fn(&e.state)
}

// works notes that the attempt works, which ends the failure before it.
func (e *Engine) works() { e.update(func(s *State) { s.Err = nil }) }

// waits notes why samples of sender wait for a writer on the other Core. A nil err
// notes that none do.
func (e *Engine) waits(sender string, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err == nil {
		delete(e.blocked, sender)
		return
	}
	e.cfg.L.Debug("samples wait for a writer there", zap.Error(err))
	e.blocked[sender] = err
}

// takeLate returns the new late spans of keys.
func (e *Engine) takeLate(keys channel.Keys) []late.Taken {
	own := set.New(keys...)
	e.mu.Lock()
	defer e.mu.Unlock()
	_, taken := e.cfg.Fills.Take(nil)
	taken, e.taken = lo.FilterReject(
		append(e.taken, taken...),
		func(t late.Taken, _ int) bool { return own.Contains(t.Channel) },
	)
	return taken
}

// counted notes that a sender found each sample from before the start of the attempt.
func (e *Engine) counted() {
	e.update(func(s *State) {
		e.uncounted--
		s.Counted = e.uncounted == 0
	})
}

// Run copies samples until ctx ends, and starts again after each failure. It returns
// ErrRefused when to start again cannot help.
func (e *Engine) Run(ctx context.Context) error {
	brk, err := breaker.NewBreaker(e.cfg.Retry)
	if err != nil {
		return err
	}
	for {
		woken := e.cfg.Woken()
		err := e.attempt(ctx)
		if errors.Is(err, ErrRefused) {
			return err
		}
		if ctx.Err() == nil {
			e.cfg.L.Debug("an attempt to copy failed", zap.Error(err))
			e.update(func(s *State) {
				// An attempt that cleared the error ended the failures before it.
				if s.Err == nil {
					brk.Reset()
				}
				s.Err, s.Counted = err, false
				clear(e.blocked)
			})
		}
		if !brk.WaitOr(ctx, woken) {
			return nil
		}
	}
}

// attempt copies samples until ctx ends or a call fails.
func (e *Engine) attempt(ctx context.Context) (err error) {
	copies, err := e.cfg.Copies(ctx)
	if err != nil {
		return err
	}
	// The other deletes wait for an Engine that copies their channels.
	e.cfg.Deletes.lack(set.New(lo.Filter(
		lo.Keys(e.cfg.Positions),
		func(key channel.Key, _ int) bool { return !lo.HasKey(copies, key) },
	)...))
	copies = lo.OmitBy(copies, func(_ channel.Key, c Copy) bool { return c.Waits })
	if len(copies) == 0 {
		// The attempts that failed copied what waits now.
		e.update(func(s *State) { s.Err, s.Counted = nil, true })
		<-ctx.Done()
		return ctx.Err()
	}
	e.cfg.L.Debug("an attempt to copy starts", zap.Int("channels", len(copies)))
	samples, thinned, groups := bySetting(copies)
	e.cfg.Fills.Restart()
	e.taken, e.uncounted = nil, len(groups)
	sCtx, cancel := signal.WithCancel(
		ctx, signal.WithInstrumentation(e.cfg.Instrumentation),
	)
	defer cancel()
	frames := newQueue(e.cfg.MaxLag.Duration(), func() {
		e.update(func(s *State) { s.Dropped = telem.Now() })
	})
	start := func(key string, sender interface {
		run(ctx context.Context) error
	},
	) {
		sCtx.Go(
			sender.run,
			signal.CancelOnFail(),
			signal.RecoverWithErrOnPanic(),
			signal.WithKey(key),
		)
	}
	if len(samples) > 0 {
		p := newPlain(samples)
		e.uncounted++
		if err := e.openStreamer(sCtx, p.keys, frames); err != nil {
			cancel()
			return errors.Combine(err, errors.Skip(sCtx.Wait(), context.Canceled))
		}
		start("live", &liveSender{Engine: e, plain: p, frames: frames})
		start(plainLate, newLateSender(e, frames, p))
		for with, copies := range thinned {
			start("late "+with.String(), &thinSender{
				slotSender: newSlotSender(e, frames, with, copies), plain: p,
				waiting: make(set.Set[channel.Key]),
			})
		}
	}
	for with, copies := range groups {
		start(with.String(), newGroupSender(e, frames, with, copies))
	}
	return sCtx.Wait()
}

// bySetting returns the copies that hold samples, those of them that hold the first
// sample of each slot by their setting, and the others by theirs.
func bySetting(copies map[channel.Key]Copy) (
	samples map[channel.Key]Copy,
	thinned, groups map[setting]map[channel.Key]Copy,
) {
	samples = make(map[channel.Key]Copy, len(copies))
	thinned = make(map[setting]map[channel.Key]Copy)
	groups = make(map[setting]map[channel.Key]Copy)
	for key, c := range copies {
		by := groups
		if c.HoldsSamples() {
			samples[key] = c
			by = thinned
		}
		if c.Slot == 0 {
			continue
		}
		with := setting{aggregation: c.Aggregation, slot: c.Slot}
		if by[with] == nil {
			by[with] = make(map[channel.Key]Copy)
		}
		by[with][key] = c
	}
	return samples, thinned, groups
}

// writersOf returns the part of copies that a writer needs.
func writersOf(copies map[channel.Key]Copy) map[channel.Key]writer.Copy {
	return lo.MapValues(
		copies, func(c Copy, _ channel.Key) writer.Copy { return c.Copy },
	)
}

func (e *Engine) owed() owed {
	return owed{fills: e.cfg.Fills, channel: e.cfg.Channel}
}

// writerConfig returns the configuration of a writer of mode with groups.
func (e *Engine) writerConfig(
	mode framer.WriterMode,
	copies map[channel.Key]writer.Copy,
	groups []channel.Keys,
) writer.Config {
	return writer.Config{
		Stream:    e.cfg.Remote.Stream,
		Copies:    copies,
		Groups:    groups,
		GiveUnits: e.cfg.GiveUnits,
		Name:      e.cfg.Name,
		Mode:      mode,
		OnRefuse:  e.onRefuse,
	}
}

// onRefuse keeps the spans that the other Core did not store.
func (e *Engine) onRefuse(res writer.Response, fills []late.Fill) {
	e.cfg.L.Debug(
		"the other Core did not store samples", zap.Bool("disk_full", res.Unsaved),
	)
	e.owe(fills)
	e.update(func(s *State) {
		if res.Unsaved {
			s.Unsaved = telem.Now()
		} else {
			s.Refused = telem.Now()
		}
	})
}

// back returns the position of the channel with key once the other Core made its
// deletes, which is pos or an earlier one.
func (e *Engine) back(key channel.Key, pos telem.TimeStamp) telem.TimeStamp {
	return max(e.cfg.Deletes.back(key, pos), e.cfg.Start)
}

// crossing returns the channels of d whose copies must lose its samples now.
func (e *Engine) crossing(ctx context.Context, d Delete) (channel.Keys, error) {
	if d.Kept {
		return nil, nil
	}
	return e.cfg.Crosses(ctx, d.Channels)
}

// owe adds fills to the late spans.
func (e *Engine) owe(fills []late.Fill) {
	for _, f := range fills {
		e.cfg.Fills.Add(f)
	}
}
