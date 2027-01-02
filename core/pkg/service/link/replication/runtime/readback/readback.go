// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package readback brings back the samples that another Core holds in its copies and
// this Core does not hold any more, such as after this Core was rebuilt.
package readback

import (
	"cmp"
	"context"
	"io"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/framer/late"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/engine"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/writer"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"golang.org/x/sync/errgroup"
)

const (
	// minWindow is the first part, and the shortest.
	minWindow = telem.Second
	// refusedWait is the wait before a second try of what this Core refused. A writer
	// that ends can hold its time until it closed.
	refusedWait = 500 * time.Millisecond
	// roomWait is the time between two looks at the free space of the disk.
	roomWait = time.Second
)

// errPartEnds ends a part early. The next part asks again what this Core holds, so what
// it stored is not read twice.
var errPartEnds = errors.New("the part ends early")

// Remote is the Core that holds the copies.
type Remote interface {
	// Download calls the route at path with req, and returns the answer in contentType.
	Download(
		ctx context.Context, path, contentType string, req ReadRequest,
	) (io.ReadCloser, error)
	// TimesWithData returns the parts of tr for which the Core stores samples of its
	// channel with key.
	TimesWithData(
		ctx context.Context, key channel.Key, tr telem.TimeRange,
	) ([]telem.TimeRange, error)
}

// Copy is the copy of a channel here.
type Copy struct {
	// Key is its key on the other Core.
	Key channel.Key
	// DataType is its data type on the other Core.
	DataType telem.DataType
	// Unit is the key of the unit of the channel here.
	Unit uint16
}

// Config is the configuration of Run.
type Config struct {
	// Remote is the Core that holds the copies.
	//
	// [REQUIRED]
	Remote Remote
	// CheckRemote returns an error when Remote does not lead to the Core that holds
	// Copies any more. Run calls it after it asked for the times of Copies, and at the
	// start of each download.
	//
	// [REQUIRED]
	CheckRemote func(context.Context) error
	// Framer writes the samples of this Core.
	//
	// [REQUIRED]
	Framer *framer.Service
	// Channel tells which times of a channel this Core stores.
	//
	// [REQUIRED]
	Channel *channel.Service
	// Copies holds the copy of each channel here to read back.
	//
	// [REQUIRED]
	Copies map[channel.Key]Copy
	// TakeUnits gives channels here their entries of channel.Channel.Units with the
	// keys that it gets, as far as they lack them. Run calls it before it writes the
	// first samples in a unit.
	//
	// [REQUIRED]
	TakeUnits func(context.Context, map[channel.Key][]channel.UnitKey) error
	// BeforeStore gets times and the channels here that may get samples in them, before
	// Run stores any.
	//
	// [REQUIRED]
	BeforeStore func(telem.TimeRange, channel.Keys)
	// Deletes holds the deletes here whose samples do not come back, except those that
	// it says the other Core keeps.
	//
	// [REQUIRED]
	Deletes []*engine.Deletes
	// Name is the name of the writers of Run.
	//
	// [REQUIRED]
	Name string
	// TimeRange holds the samples to read back.
	//
	// [REQUIRED]
	TimeRange telem.TimeRange
	// OnState gets each new State.
	//
	// [REQUIRED]
	OnState func(State)
	// CommitInterval is the time between two commits in a part. An error loses what
	// came since the last one, so a new Run reads it again.
	//
	// [OPTIONAL] - Defaults to 5 s
	CommitInterval telem.TimeSpan
	// MaxPart is the time after which a part ends. Until then, a person cannot delete
	// the samples that it stored.
	//
	// [OPTIONAL] - Defaults to 2 min
	MaxPart telem.TimeSpan
}

var (
	_ config.Config[Config] = Config{}
	// defaultConfig is what a Config leaves zero.
	defaultConfig = Config{
		CommitInterval: 5 * telem.Second,
		MaxPart:        2 * telem.Minute,
	}
)

// Override implements config.Config.
func (c Config) Override(other Config) Config {
	c.Remote = override.Nil(c.Remote, other.Remote)
	c.CheckRemote = override.Nil(c.CheckRemote, other.CheckRemote)
	c.Framer = override.Nil(c.Framer, other.Framer)
	c.Channel = override.Nil(c.Channel, other.Channel)
	c.Copies = override.Nil(c.Copies, other.Copies)
	c.TakeUnits = override.Nil(c.TakeUnits, other.TakeUnits)
	c.BeforeStore = override.Nil(c.BeforeStore, other.BeforeStore)
	c.Deletes = override.Slice(c.Deletes, other.Deletes)
	c.Name = override.String(c.Name, other.Name)
	c.TimeRange = override.Zero(c.TimeRange, other.TimeRange)
	c.OnState = override.Nil(c.OnState, other.OnState)
	c.CommitInterval = override.Numeric(c.CommitInterval, other.CommitInterval)
	c.MaxPart = override.Numeric(c.MaxPart, other.MaxPart)
	return c
}

// Validate implements config.Config.
func (c Config) Validate() error {
	v := validate.New()
	v.NotNil("remote", c.Remote)
	v.NotNil("check_remote", c.CheckRemote)
	v.NotNil("framer", c.Framer)
	v.NotNil("channel", c.Channel)
	v.NotNil("copies", c.Copies)
	v.NotNil("take_units", c.TakeUnits)
	v.NotNil("before_store", c.BeforeStore)
	v.NotEmptySlice("deletes", c.Deletes)
	v.NotEmptyString("name", c.Name)
	v.Ternary(
		"time_range", c.TimeRange.Start >= c.TimeRange.End, "must end after its start",
	)
	v.NotNil("on_state", c.OnState)
	v.Positive("commit_interval", c.CommitInterval)
	v.Positive("max_part", c.MaxPart)
	return v.Error()
}

// State is how far a Run is.
type State struct {
	// Done is the part of the times of the other Core, from 0 to 1, that this Core held
	// before Run or that Run is done with. It changes at the end of a part, also when
	// this Core stored some of the part before.
	Done float64
	// NoRoom is true while Run waits for free space on the disk of this Core.
	NoRoom bool
}

// Refused holds what Run left out.
type Refused struct {
	// Channels are the channels here with a time that another writer held. Run did not
	// bring back their samples around it.
	Channels channel.Keys
	// Err is why this Core refused the last of them, or nil without one.
	Err error
}

// Run brings back each sample in cfg.TimeRange that the other Core holds and this Core
// does not. It takes one part of the time after another, the newest first, and reads
// each part from its start. After an error, or when ctx ends, a new Run goes on: it
// asks both Cores again. A channel that this Core refuses does not hold up the others.
func Run(ctx context.Context, cfgs ...Config) (Refused, error) {
	cfg, err := config.New(defaultConfig, cfgs...)
	if err != nil {
		return Refused{}, err
	}
	r := &run{
		cfg:     cfg,
		window:  engine.Window{Span: minWindow, Min: minWindow},
		clocks:  make(map[channel.Key]uint32),
		units:   make(set.Set[stored]),
		here:    make(map[channel.Key]writer.Copy, len(cfg.Copies)),
		refused: make(set.Set[channel.Key]),
	}
	for key, c := range cfg.Copies {
		r.here[c.Key] = writer.Copy{
			Key: key, DataType: c.DataType, Unit: c.Unit,
		}
	}
	if err = r.find(ctx); err != nil {
		return Refused{}, err
	}
	for {
		part, ok := r.next()
		if !ok {
			return Refused{
				Channels: slices.Sorted(maps.Keys(r.refused)), Err: r.why,
			}, nil
		}
		if err = r.waitForRoom(ctx); err != nil {
			return Refused{}, err
		}
		if err = r.readPart(ctx, part); err != nil {
			return Refused{}, err
		}
	}
}

// stored is a unit of the samples of a channel here.
type stored struct {
	channel channel.Key
	unit    uint16
}

// run is one Run.
type run struct {
	cfg Config
	// here holds the channel here of each copy, by the key of the copy.
	here map[channel.Key]writer.Copy
	// left holds the times of each channel here still to read.
	left map[channel.Key][]telem.TimeRange
	// total is the seconds that the other Core holds, summed over the channels.
	total float64
	// clocks holds the clock there of each channel here in the last frame with it.
	clocks map[channel.Key]uint32
	// units holds the units that TakeUnits got.
	units  set.Set[stored]
	window engine.Window
	// began is when the part began, and committed is the time of its last commit.
	began, committed time.Time
	// deletes is the count of the deletes here when the part looked at them.
	deletes uint64
	refused set.Set[channel.Key]
	why     error
}

// find finds the times of each channel that the other Core holds and this Core does
// not. It asks once for each channel, since a question takes a round trip.
func (r *run) find(ctx context.Context) error {
	var mu sync.Mutex
	r.left = make(map[channel.Key][]telem.TimeRange, len(r.cfg.Copies))
	asks, askCtx := errgroup.WithContext(ctx)
	asks.SetLimit(engine.MaxAsks)
	for key, c := range r.cfg.Copies {
		asks.Go(func() error {
			held, err := r.cfg.Remote.TimesWithData(askCtx, c.Key, r.cfg.TimeRange)
			// Someone can delete the copy at any time.
			if err = errors.Skip(err, query.ErrNotFound); err != nil {
				return err
			}
			here, err := r.cfg.Channel.TimesWithData(askCtx, key, r.cfg.TimeRange)
			if err != nil {
				return err
			}
			mu.Lock()
			defer mu.Unlock()
			r.left[key] = telem.SubtractTimeRanges(held, here)
			r.total += seconds(held)
			return nil
		})
	}
	if err := asks.Wait(); err != nil {
		return err
	}
	// Another Core at the same address does not know the copies.
	return r.cfg.CheckRemote(ctx)
}

// next returns the newest part still to read, or false when nothing is left.
func (r *run) next() (telem.TimeRange, bool) {
	var end telem.TimeStamp
	for _, ranges := range r.left {
		if n := len(ranges); n > 0 {
			end = max(end, ranges[n-1].End)
		}
	}
	start := max(r.cfg.TimeRange.Start, end-telem.TimeStamp(r.window.Span))
	return start.Range(end), end > r.cfg.TimeRange.Start
}

// timeLeft returns the seconds still to read, summed over the channels.
func (r *run) timeLeft() float64 {
	var left float64
	for _, ranges := range r.left {
		left += seconds(ranges)
	}
	return left
}

func seconds(ranges []telem.TimeRange) float64 {
	return lo.SumBy(ranges, func(tr telem.TimeRange) float64 {
		return tr.Span().Duration().Seconds()
	})
}

// hasRoom reports whether the disk has room for samples that nobody waits for.
func (r *run) hasRoom() bool {
	space, ok := r.cfg.Framer.DiskSpace()
	return !ok || space.HasBackgroundRoom()
}

// waitForRoom waits until the disk has room for samples that nobody waits for.
func (r *run) waitForRoom(ctx context.Context) error {
	done := 1 - r.timeLeft()/r.total
	for {
		hasRoom := r.hasRoom()
		r.cfg.OnState(State{Done: done, NoRoom: !hasRoom})
		if hasRoom {
			return ctx.Err()
		}
		if err := wait(ctx, roomWait); err != nil {
			return err
		}
	}
}

func wait(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// readPart reads part, and makes the next one longer or shorter by the time it took.
func (r *run) readPart(ctx context.Context, part telem.TimeRange) error {
	r.began = time.Now()
	err := r.read(ctx, part, slices.Sorted(maps.Keys(r.left)))
	if errors.IsAny(err, errPartEnds, storage.ErrDiskFull) {
		r.window.Reset()
		if errors.Is(err, errPartEnds) {
			return ctx.Err()
		}
		return wait(ctx, roomWait)
	}
	if err != nil {
		return err
	}
	r.settle(part, slices.Collect(maps.Keys(r.left)))
	r.window.Took(time.Since(r.began))
	return nil
}

// settle takes part out of what is left of keys.
func (r *run) settle(part telem.TimeRange, keys channel.Keys) {
	for _, key := range keys {
		r.left[key] = telem.SubtractTimeRanges(r.left[key], []telem.TimeRange{part})
	}
}

// read reads the samples of keys in part. When this Core refuses them twice, it reads
// each half alone, so that it leaves out only the channels that this Core refuses.
// Channels that share a clock stay together.
func (r *run) read(ctx context.Context, part telem.TimeRange, keys channel.Keys) error {
	err := r.write(ctx, part, keys)
	if !isRefusal(err) {
		return err
	}
	if err = wait(ctx, refusedWait); err != nil {
		return err
	}
	if err = r.write(ctx, part, keys); !isRefusal(err) {
		return err
	}
	groups := r.groups(keys)
	if len(groups) == 1 {
		r.refused.Add(keys...)
		r.why = err
		// The rest of the part can end early, and then comes again without them.
		r.settle(part, keys)
		return nil
	}
	half := len(groups) / 2
	if err = r.read(ctx, part, slices.Concat(groups[:half]...)); err != nil {
		return err
	}
	return r.read(ctx, part, slices.Concat(groups[half:]...))
}

// isRefusal reports whether err says that this Core holds a time already, or that
// another writer holds it.
func isRefusal(err error) bool {
	return errors.IsAny(err, cesium.ErrWriteConflict, control.ErrHeld)
}

// groups returns keys, channels here, by the clock that they shared last on the other
// Core. A Writer splits a group that is wrong.
func (r *run) groups(keys channel.Keys) []channel.Keys {
	return lo.PartitionBy(keys, func(key channel.Key) uint32 { return r.clocks[key] })
}

// missing returns the copies of keys to read in part, by the time to read. A channel
// that lacks anything in part gives all of its times that this Core does not hold, so
// that channels which hold nothing here share one download. The times of a delete in
// Config.Deletes are not missing.
func (r *run) missing(
	ctx context.Context,
	part telem.TimeRange,
	keys channel.Keys,
) (map[telem.TimeRange]channel.Keys, error) {
	// The count comes first: a delete after it ends the part before the next commit.
	r.deletes = r.countDeletes()
	deleted := make(map[channel.Key][]telem.TimeRange)
	for _, deletes := range r.cfg.Deletes {
		for _, d := range deletes.All() {
			if d.Kept {
				continue
			}
			for _, key := range d.Channels {
				deleted[key] = append(deleted[key], d.TimeRange)
			}
		}
	}
	reads := make(map[telem.TimeRange]channel.Keys)
	for _, key := range keys {
		// The times outside part.
		out := []telem.TimeRange{{End: part.Start}, part.End.Range(telem.TimeStampMax)}
		left := telem.SubtractTimeRanges(r.left[key], out)
		if len(left) == 0 {
			continue
		}
		held, err := r.cfg.Channel.TimesWithData(ctx, key, part)
		if err != nil {
			return nil, err
		}
		for _, tr := range telem.SubtractTimeRanges(
			[]telem.TimeRange{part}, slices.Concat(held, deleted[key]),
		) {
			// The other Core can hold nothing between two times that this Core holds.
			if lo.SomeBy(left, tr.OverlapsWith) {
				reads[tr] = append(reads[tr], r.cfg.Copies[key].Key)
			}
		}
	}
	return reads, nil
}

// write writes what this Core does not hold of keys in part, with one writer. After an
// error, some of it can be stored.
func (r *run) write(
	ctx context.Context,
	part telem.TimeRange,
	keys channel.Keys,
) (err error) {
	reads, err := r.missing(ctx, part, keys)
	if err != nil || len(reads) == 0 {
		return err
	}
	from := make(map[channel.Key]telem.TimeStamp)
	for tr, copies := range reads {
		for _, key := range copies {
			from[key] = part.Start
		}
		r.cfg.BeforeStore(tr, lo.Map(copies, func(key channel.Key, _ int) channel.Key {
			return r.here[key].Key
		}))
	}
	read := lo.Filter(keys, func(key channel.Key, _ int) bool {
		return lo.HasKey(from, r.cfg.Copies[key].Key)
	})
	w, err := writer.Open(ctx, writer.Config{
		Stream: writer.Local(r.cfg.Framer),
		Copies: lo.PickByKeys(r.here, slices.Collect(maps.Keys(from))),
		Groups: lo.Map(r.groups(read), func(keys channel.Keys, _ int) channel.Keys {
			return lo.Map(keys, func(key channel.Key, _ int) channel.Key {
				return r.cfg.Copies[key].Key
			})
		}),
		GiveUnits: r.takeUnits,
		Name:      r.cfg.Name,
		Mode:      framer.WriterModePersistOnly,
		// A new Run asks both Cores again, so there is nothing to note.
		OnSkip:   func([]late.Fill) {},
		OnStore:  func([]late.Fill) {},
		OnRefuse: func(writer.Response, []late.Fill) {},
		OnHold:   func(channel.Keys, writer.Hold) {},
	}, from)
	if err != nil {
		return err
	}
	// What came since the last commit can hold samples that a person deleted.
	defer func() { err = errors.Combine(errors.Skip(err, io.EOF), w.Discard()) }()
	r.committed = time.Now()
	for _, tr := range slices.SortedFunc(
		maps.Keys(reads),
		func(a, b telem.TimeRange) int { return cmp.Compare(a.Start, b.Start) },
	) {
		if err = r.download(ctx, w, reads[tr], tr); err != nil {
			return err
		}
	}
	return r.commit(w)
}

// checkDeletes returns errPartEnds when a person deleted samples since the part looked
// at the deletes. Call it before each step of a Writer that can store samples.
func (r *run) checkDeletes() error {
	if r.countDeletes() != r.deletes {
		return errPartEnds
	}
	return nil
}

// countDeletes returns how many deletes the Deletes of r took.
func (r *run) countDeletes() uint64 {
	return lo.SumBy(r.cfg.Deletes, (*engine.Deletes).Count)
}

// commit stores what w wrote.
func (r *run) commit(w *writer.Writer) error {
	if err := r.checkDeletes(); err != nil {
		return err
	}
	r.committed = time.Now()
	return w.Commit()
}

// maybeCommit commits w once a commit is due. It returns errPartEnds after a commit
// when the disk has little room left, or when the part took long.
func (r *run) maybeCommit(w *writer.Writer) error {
	ends := !r.hasRoom() || time.Since(r.began) >= r.cfg.MaxPart.Duration()
	if !ends && time.Since(r.committed) < r.cfg.CommitInterval.Duration() {
		return nil
	}
	if err := r.commit(w); err != nil {
		return err
	}
	if ends {
		return errPartEnds
	}
	return nil
}

// look takes the clocks of fr.
func (r *run) look(fr framer.Frame) {
	for i, key := range fr.RawKeys() {
		if c, ok := r.here[key]; ok {
			r.clocks[c.Key] = fr.RawSeriesAt(i).Clock
		}
	}
}

// takeUnits gives the channel here of each copy the unit that its next samples have.
func (r *run) takeUnits(ctx context.Context, units map[channel.Key]uint16) error {
	taken := make(map[channel.Key][]channel.UnitKey)
	for copied, unit := range units {
		key := r.here[copied].Key
		if u := (stored{channel: key, unit: unit}); !r.units.Contains(u) {
			r.units.Add(u)
			taken[key] = append(taken[key], channel.UnitKey(unit))
		}
	}
	if len(taken) == 0 {
		return nil
	}
	return r.cfg.TakeUnits(ctx, taken)
}

// download writes the samples of copies in tr with w.
func (r *run) download(
	ctx context.Context,
	w *writer.Writer,
	copies channel.Keys,
	tr telem.TimeRange,
) (err error) {
	body, err := r.cfg.Remote.Download(ctx, readPath, frameContentType, ReadRequest{
		Keys: copies, TimeRanges: []telem.TimeRange{tr},
		Units: framer.UnitSelection{Stored: true},
	})
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, body.Close()) }()
	// The download ends with its connection, so it comes from the Core that answers
	// now.
	if err = r.cfg.CheckRemote(ctx); err != nil {
		return err
	}
	frames := newRecords(body, copies, lo.Map(
		copies,
		func(key channel.Key, _ int) telem.DataType { return r.here[key].DataType },
	))
	for {
		fr, err := frames.next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		r.look(fr)
		// A new stretch of a clock stores what w wrote before it.
		if err = r.checkDeletes(); err != nil {
			return err
		}
		if err = w.Write(ctx, fr); err != nil {
			return err
		}
		if err = w.TakeAnswers(); err != nil {
			return err
		}
		if err = r.maybeCommit(w); err != nil {
			return err
		}
	}
}
