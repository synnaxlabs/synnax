// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package runtime

import (
	"context"
	"maps"
	"sync"
	"sync/atomic"
	"time"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/engine"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/ranges"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/remote"
	"github.com/synnaxlabs/x/breaker"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
)

const (
	// reportInterval is how often a worker looks for a problem of its engine.
	reportInterval = time.Second
	// problemAge is how long a problem shows after it was last seen, so that a line
	// that is slow again and again gives one warning.
	problemAge = 30 * telem.Second
	// refusalRetries is how many follow intervals go by between two tries of what the
	// other Core refused, such as a unit or a path. Each try reads every copy.
	refusalRetries = 12
	// engineName is what the other Core shows for the writers of the copies.
	engineName = "Replication"
	// failureRetries is how many follow intervals a worker waits after a failure that
	// only a person can end, unless something changes on this Core before.
	failureRetries = 12
)

var (
	// errChanged ends the copy when it must start again: the link leads to another Core
	// than before, that Core was rebuilt, or the policies cover other channels.
	errChanged = errors.New("the target or the channels of the copy changed")
	errSelf    = failure{
		message: "The link leads back to this Core",
		description: "Its policies copy nothing. Point the link to another Core, or " +
			"delete it. " + holds,
	}
)

// failure stops a worker until something changes. Its texts are for a person.
type failure struct{ message, description string }

// Error implements error.
func (f failure) Error() string { return f.message + ": " + f.description }

// unreadError is the failure of the copy to a Core while this one cannot read, because
// of err, what it knows of that Core.
func unreadError(err error) error {
	return failure{
		message: "Cannot read what is already copied",
		description: "Nothing is copied, so that nothing comes back that a person " +
			"deleted on the other Core. " + holds + " To go on, choose \"Copy again\". " +
			"That also copies again what was deleted there, and replaces old samples " +
			"there with what the policies say now. " + errorText(err),
	}
}

// takenError refuses a second link to a Core that gets its copies over the link with
// the name first.
func takenError(first string) error {
	return failure{
		message: "Another link already copies to the same Core",
		description: "The policies of this link copy nothing, since " + first +
			" leads to the same Core. Move them to that link, or delete one of the two " +
			"links. " + holds,
	}
}

// refusedBy returns the failure of a copy whose samples the Core with name refused with
// no cause that the copy can find.
func refusedBy(name string) error {
	return failure{
		message: name + " refused samples",
		description: "It holds no others at their time, so this is a fault in Synnax. " +
			"The samples stay on this Core, which sends them again by itself. Report " +
			"the fault if it comes back.",
	}
}

// worker copies to the Core of one link what its policies cover, and reads samples back
// from it.
type worker struct {
	cfg      Config
	link     link.Key
	progress *registry
	ranges   *ranges.Registry
	reporter *reporter
	// look makes the Runtime look which links still need a worker.
	look func()
	// changed is set while the worker has not looked at the last change of a record
	// that decides what it copies.
	changed atomic.Bool
	// cameUp is set while the worker has not looked whether the link leads to the same
	// Core since it came up.
	cameUp atomic.Bool
	// waker ends each wait after a failure once the link came up, and once a person
	// asked for a read-back or stopped one.
	waker waker
	work  signal.Context
	stop  context.CancelFunc
}

// openWorker opens the worker of the link with key. The caller must close it.
func openWorker(
	ctx context.Context,
	cfg Config,
	key link.Key,
	progress *registry,
	ranges *ranges.Registry,
	look func(),
) *worker {
	w := &worker{
		cfg:      cfg,
		link:     key,
		progress: progress,
		ranges:   ranges,
		look:     look,
		waker:    waker{next: make(chan struct{})},
		reporter: newReporter(cfg, key, progress),
	}
	w.work, w.stop = signal.WithCancel(
		ctx, signal.WithInstrumentation(cfg.Instrumentation),
	)
	w.work.Go(w.run, signal.RecoverWithErrOnPanic())
	return w
}

// close ends the worker. Its status stays.
func (w *worker) close() {
	w.stop()
	if err := w.work.Wait(); err != nil && !errors.Is(err, context.Canceled) {
		w.cfg.L.Error("the replication over a link failed", zap.Error(err))
	}
}

// run copies until ctx ends. After a failure that only a person can end, it tries again
// once something changes here, and from time to time.
func (w *worker) run(ctx context.Context) error {
	for ctx.Err() == nil {
		woken := w.waker.woken()
		if err := w.copy(ctx); ctx.Err() == nil {
			w.reporter.fail(ctx, err)
			w.waitForChange(ctx, woken)
		}
	}
	return nil
}

func (w *worker) waitForChange(ctx context.Context, woken <-chan struct{}) {
	ticker := time.NewTicker(w.cfg.FollowInterval.Duration())
	defer ticker.Stop()
	for range failureRetries {
		select {
		case <-ctx.Done():
			return
		case <-woken:
			return
		case <-ticker.C:
			if w.changed.Swap(false) {
				return
			}
		}
	}
}

// copy copies until ctx ends or a failure that a new try does not end.
func (w *worker) copy(ctx context.Context) error {
	there := &there{
		Core:      remote.NewCore(w.cfg.Link, w.link),
		here:      w.cfg.ClusterKey,
		onSend:    func(size telem.Size) { w.cfg.Link.CountSent(w.link, size) },
		onReceive: func(size telem.Size) { w.cfg.Link.CountReceived(w.link, size) },
	}
	defer there.Close()
	var from *next
	for {
		after, err := w.copyTo(ctx, there, from)
		if !errors.Is(err, errChanged) {
			after.close()
			return err
		}
		from = after
	}
}

// target is the Core that a worker copies to.
type target struct {
	id       remote.Identity
	progress *progress
	// placement is what the start did on the other Core. Its layout is not kept.
	*placement
	// failure is why the start after a change waits.
	failure error
}

// copyTo copies to the other Core until ctx ends, or returns errChanged. It starts
// from what the copy before it left in from, or else on its own. What it returns is for
// the copy after it, and nil when that one must start on its own.
func (w *worker) copyTo(
	ctx context.Context,
	there *there,
	from *next,
) (after *next, err error) {
	defer from.close()
	w.reporter.compare(ctx)
	to, err := w.reach(ctx, there, from)
	if err != nil || ctx.Err() != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	onChange := func() { cancel(errChanged) }
	if to.hasRules {
		defer w.copyRanges(ctx, there, to, onChange)()
	}
	defer w.bringBack(ctx, there, to)()
	e, err := w.newEngine(there, to, from, onChange)
	if err != nil {
		return nil, err
	}
	stop := to.progress.follow(e)
	// The ctx has ended by then, and the progress must still be saved.
	defer stop(context.WithoutCancel(ctx))
	// This one comes before e looks for older samples, and says so.
	to.progress.save(ctx)
	reports, end := signal.WithCancel(
		ctx, signal.WithInstrumentation(w.cfg.Instrumentation),
	)
	reports.Go(func(ctx context.Context) error {
		var changed bool
		if after, changed = w.report(ctx, there, to, e); changed {
			onChange()
		}
		return nil
	}, signal.RecoverWithErrOnPanic())
	err = e.Run(ctx)
	end()
	err = errors.Combine(err, reports.Wait())
	if errors.Is(err, engine.ErrRefused) {
		return after, refusedBy(to.there)
	}
	if errors.Is(context.Cause(ctx), errChanged) {
		return after, errChanged
	}
	return after, err
}

// crossing returns those of keys whose copies must lose what is deleted here: none when
// the other Core keeps all, and else those that a policy covers now.
func (w *worker) crossing(
	ctx context.Context,
	keys channel.Keys,
) (crossing channel.Keys, err error) {
	err = w.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		d, err := w.cfg.Replication.Destination(ctx, snap, w.link)
		if err != nil || d.KeepDeleted {
			return err
		}
		crossing, err = w.cfg.Replication.Covers(ctx, snap, w.link, keys...)
		return err
	})
	return crossing, err
}

// newEngine returns the engine of one attempt. It calls onChange when the copies on the
// other Core are out of date, so that the start must do its work again.
func (w *worker) newEngine(
	there *there,
	to target,
	from *next,
	onChange func(),
) (*engine.Engine, error) {
	restart := func(err error) error {
		if errors.Is(err, errChanged) {
			onChange()
		}
		return err
	}
	given := &givenUnits{}
	return engine.New(engine.Config{
		Instrumentation: w.cfg.Instrumentation,
		Remote:          there,
		Dialed:          from.dialed(),
		Framer:          w.cfg.Framer,
		Channel:         w.cfg.Channel,
		Fills:           to.progress.fills,
		Deletes:         to.progress.deletes,
		Asked:           to.progress.asked,
		Crosses:         w.crossing,
		Positions:       to.progress.start(),
		Start:           to.destination.From,
		Name:            engineName,
		Retry:           w.cfg.Retry,
		Woken:           w.waker.woken,
		Copies: func(ctx context.Context) (map[channel.Key]engine.Copy, error) {
			if n := from.take(); n != nil {
				to.progress.findDeleted(n.held.copies)
				to.progress.refuseUnits(n.refusedUnits)
				given.add(n.mirrored)
				return to.progress.withSince(n.copies), nil
			}
			copies, err := w.copiesOf(ctx, there, to, given)
			return to.progress.withSince(copies), restart(err)
		},
		GiveUnits: func(ctx context.Context, units map[channel.Key]uint16) error {
			return restart(w.giveUnits(ctx, there, to, given, units))
		},
	})
}

// copyRanges copies the ranges of this Core until the caller calls stop. It calls
// onChange when the link does not lead to the Core of to any more.
func (w *worker) copyRanges(
	ctx context.Context,
	there *there,
	to target,
	onChange func(),
) (stop func()) {
	return w.ranges.Start(ctx, ranges.Target{
		Core: there.Core, Identity: to.id, Link: w.link,
		From: to.destination.From, Woken: w.waker.woken, OnChange: onChange,
	})
}

// reach makes the copies on the other Core, unless from holds them, and tries again
// until ctx ends or the other Core cannot be the target.
func (w *worker) reach(
	ctx context.Context,
	there *there,
	from *next,
) (target, error) {
	brk, err := breaker.NewBreaker(
		engine.DefaultConfig.Retry.Override(w.cfg.Retry),
	)
	if err != nil {
		return target{}, err
	}
	for first := true; ; first = false {
		woken := w.waker.woken()
		var to target
		if first && from != nil {
			to, err = w.adopt(ctx, from)
		} else {
			to, err = w.prepare(ctx, there)
		}
		if err == nil || errors.As(err, new(failure)) {
			return to, err
		}
		if ctx.Err() == nil {
			w.reporter.wait(ctx, err)
		}
		if !brk.WaitOr(ctx, woken) {
			return target{}, nil
		}
	}
}

// prepare makes the copies that the other Core does not have, and gives the others the
// name, data type, and description of their channel.
func (w *worker) prepare(
	ctx context.Context,
	there *there,
) (target, error) {
	w.cameUp.Store(false)
	id, err := there.Identity(ctx)
	if err != nil {
		return target{}, err
	}
	if id.ClusterKey == there.here {
		return target{}, errSelf
	}
	if err = w.progress.readable(id.ClusterKey); err != nil {
		return target{}, err
	}
	p, err := w.cfg.newPlacement(ctx, w.link)
	if err != nil {
		return target{}, err
	}
	to := target{id: id}
	if to.progress, err = w.progress.claim(
		ctx, id.ClusterKey, w.link, p.destination,
	); err != nil {
		return target{}, err
	}
	to.progress.cover(p)
	held, err := there.holdings(ctx, id.StoreKey)
	if err != nil {
		return target{}, err
	}
	adopted, err := there.timesOf(ctx, held.copies, to.progress.older(p.here, held))
	if err != nil {
		return target{}, err
	}
	unknown := to.progress.know(p.here, p.stored, held)
	p.paired = to.progress.pairs()
	if err = there.makeCopies(ctx, p, held, unknown); err != nil {
		return target{}, err
	}
	made := set.New(lo.Map(p.channels, func(ch thereChannel, _ int) channel.Key {
		return ch.Origin.Channel
	})...)
	to.progress.begin(p.pairs(), lo.Filter(unknown, func(c copied, _ int) bool {
		return lo.HasKey(held.copies, c.Key()) || made.Contains(c.Key())
	}), adopted)
	to.placement, p.layout = p, nil
	return to, nil
}

// check returns errChanged when there leads to another Core than the target, or when
// that Core was rebuilt.
func (t target) check(ctx context.Context, there *there) error {
	id, err := there.Identity(ctx)
	if err != nil {
		return err
	}
	if id != t.id {
		return errChanged
	}
	return nil
}

// held returns the copies that the target holds now, by the channel here. It fails as
// check does.
func (t target) held(
	ctx context.Context,
	there *there,
) (map[channel.Key]thereChannel, error) {
	copies, err := there.copies(ctx)
	if err != nil {
		return nil, err
	}
	// The check comes after the copies, so they are the ones of the target.
	if err = t.check(ctx, there); err != nil {
		return nil, err
	}
	return copies, nil
}

// copiesOf returns the copies that the Core of to holds now, and gives them the units
// of their channels. A copy that did not get them waits. It returns errChanged when the
// link leads to another Core, that Core was rebuilt, or the policies changed.
func (w *worker) copiesOf(
	ctx context.Context,
	there *there,
	to target,
	given *givenUnits,
) (map[channel.Key]engine.Copy, error) {
	held, err := to.held(ctx, there)
	if err != nil {
		return nil, err
	}
	// The engine can reach the other Core before follow could take over a change.
	p, err := w.cfg.newPlacement(ctx, w.link)
	if err != nil {
		return nil, err
	}
	if !p.isSame(to.placement) {
		return nil, errChanged
	}
	to.progress.findDeleted(held)
	copies, channels, refused, err := w.mirrorCopies(ctx, there, to.here, held)
	if err != nil {
		return nil, err
	}
	given.add(channels)
	to.progress.refuseUnits(refused)
	return copies, nil
}

// mirrorCopies returns the copies of here in held, those on the other Core, and gives
// them the units of channels, which this Core stores for here now. A copy that did not
// get them waits, and refused says why.
func (w *worker) mirrorCopies(
	ctx context.Context,
	there *there,
	here []copied,
	held map[channel.Key]thereChannel,
) (
	copies map[channel.Key]engine.Copy,
	channels map[channel.Key]channel.Channel,
	refused map[channel.Key]string,
	err error,
) {
	channels, refused, err = w.mirrorStored(ctx, there, held, lo.Map(
		here, func(c copied, _ int) channel.Key { return c.Key() },
	))
	if err != nil {
		return nil, nil, nil, err
	}
	copies = make(map[channel.Key]engine.Copy, len(here))
	for _, c := range here {
		copied, ok := held[c.Key()]
		if !ok {
			continue
		}
		ch := channels[c.Key()]
		unit, lost := uint16(ch.Unit), copied.hasLostUnit(ch)
		if lost {
			unit = telem.UnknownUnit
		}
		copies[c.Key()] = engine.Copy{
			Key: copied.Key, DataType: c.DataType, Unit: unit, LostUnit: lost,
			Slot: c.slot, Aggregation: c.aggregation(),
			Replaced: !isWhole(*copied.Origin),
			Waits:    lo.HasKey(refused, c.Key()),
		}
	}
	return copies, channels, refused, nil
}

// mirrorStored gives the copies of the channels with keys the units that this Core
// stores for them now, which can be newer than those of the placement. It returns the
// channels, and why the other Core refused the units of some of them.
func (w *worker) mirrorStored(
	ctx context.Context,
	there *there,
	held map[channel.Key]thereChannel,
	keys channel.Keys,
) (
	channels map[channel.Key]channel.Channel,
	refused map[channel.Key]string,
	err error,
) {
	var stored []channel.Channel
	if err = w.cfg.Channel.NewRetrieve().
		Where(channel.MatchKeys(keys...)).
		SkipMissingKeys().
		Entries(&stored).
		Exec(ctx, w.cfg.DB); err != nil {
		return nil, nil, err
	}
	refused, err = there.mirrorUnits(ctx, stored, held)
	return lo.KeyBy(stored, channel.Channel.Key), refused, err
}

// givenUnits holds the units that the copies have, by the channel here.
type givenUnits struct {
	mu    sync.Mutex
	units map[channel.Key]map[channel.UnitKey]string
}

// add records that the copies of channels have their units.
func (g *givenUnits) add(channels map[channel.Key]channel.Channel) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.units == nil {
		g.units = make(map[channel.Key]map[channel.UnitKey]string, len(channels))
	}
	for key, ch := range channels {
		g.units[key] = ch.Units
	}
}

// lacking returns the channels here whose copy lacks its unit of units.
func (g *givenUnits) lacking(units map[channel.Key]uint16) channel.Keys {
	g.mu.Lock()
	defer g.mu.Unlock()
	var keys channel.Keys
	for key, unit := range units {
		if unit == uint16(channel.UnlabeledUnit) || unit == telem.UnknownUnit {
			continue
		}
		if _, ok := g.units[key][channel.UnitKey(unit)]; !ok {
			keys = append(keys, key)
		}
	}
	return keys
}

// giveUnits gives the copies the units that they lack, so that a unit that a person
// sets while the samples flow ends no attempt. It returns errChanged when the other
// Core refuses one: the next start makes only the channel of that unit wait.
func (w *worker) giveUnits(
	ctx context.Context,
	there *there,
	to target,
	given *givenUnits,
	units map[channel.Key]uint16,
) error {
	keys := given.lacking(units)
	if len(keys) == 0 {
		return nil
	}
	held, err := to.held(ctx, there)
	if err != nil {
		return err
	}
	channels, refused, err := w.mirrorStored(ctx, there, held, keys)
	if err != nil {
		return err
	}
	if len(refused) > 0 {
		return errChanged
	}
	given.add(channels)
	return nil
}

// follow takes over what changed in the policies and their channels, and returns true
// when the copy must start again for it. A new name, description, or unit needs no
// start.
func (w *worker) follow(ctx context.Context, there *there, to *target) bool {
	p, err := w.cfg.newPlacement(ctx, w.link)
	if err != nil {
		return true
	}
	// The Runtime can look at a change before the progress exists.
	to.progress.cover(p)
	if !p.isSame(to.placement) {
		return true
	}
	if p.isNamed(to.placement) {
		to.there = p.there
		return false
	}
	// Only a start finds again which paths are taken.
	if len(to.taken) > 0 {
		return true
	}
	held, err := there.holdings(ctx, to.id.StoreKey)
	if err != nil {
		return true
	}
	if err = there.plan(ctx, p, held, nil); err != nil {
		return true
	}
	if err = there.update(ctx, p, held.copies); err != nil {
		return true
	}
	refused, err := there.mirrorUnits(
		ctx,
		lo.Map(p.here, func(c copied, _ int) channel.Channel { return c.Channel }),
		held.copies,
	)
	// A start makes the channels whose units are refused wait, and takes back the rest.
	if err != nil || !maps.Equal(refused, to.progress.refusals()) {
		return true
	}
	p.unlicensed, p.layout = to.unlicensed, nil
	to.placement = p
	return false
}

// isCurrent reports whether to has what the policies cover now. It reads them only
// while a change waits for follow.
func (w *worker) isCurrent(ctx context.Context, to target) bool {
	if !w.changed.Load() {
		return true
	}
	p, err := w.cfg.newPlacement(ctx, w.link)
	return err == nil && p.isSame(to.placement)
}

// retryUnits tries again to give their units to the copies that refused them, and
// returns true when one took them. The copy must then start again to send its samples.
func (w *worker) retryUnits(ctx context.Context, there *there, to target) bool {
	before := to.progress.refusals()
	if len(before) == 0 {
		return false
	}
	// The copy itself shows the error of a call, since it calls the same Core.
	held, err := to.held(ctx, there)
	if err != nil {
		return false
	}
	refused, err := there.mirrorUnits(
		ctx,
		lo.FilterMap(to.here, func(c copied, _ int) (channel.Channel, bool) {
			return c.Channel, lo.HasKey(before, c.Key())
		}),
		held,
	)
	return err == nil && len(refused) < len(before)
}

// retry tries again what the other Core refused, and returns true when it takes some of
// that now. The copy must then start again, from after when it is not nil. Otherwise to
// gets the paths that are taken now.
func (w *worker) retry(
	ctx context.Context,
	there *there,
	to *target,
) (after *next, changed bool) {
	if w.retryUnits(ctx, there, *to) {
		return nil, true
	}
	if len(to.taken) == 0 && to.unlicensed == 0 {
		return nil, false
	}
	// The copy itself shows the error of a call, since it calls the same Core.
	after, err := w.ahead(ctx, there, *to)
	if err != nil {
		return nil, errors.Is(err, errChanged)
	}
	// One path can stop many channels, so the number of paths says nothing.
	if !to.waiting().IsSubsetOf(after.waiting()) || after.unlicensed < to.unlicensed {
		return after, true
	}
	shown := *to.placement
	shown.taken, shown.unlicensed = after.taken, after.unlicensed
	to.placement = &shown
	after.close()
	return nil, false
}

// isOther reports whether the link leads to another Core than to since it came up. A
// copy with nothing to send has no other call that would fail. It looks again the next
// time when it cannot tell.
func (w *worker) isOther(ctx context.Context, there *there, to target) bool {
	if !w.cameUp.Swap(false) {
		return false
	}
	err := to.check(ctx, there)
	if err != nil && !errors.Is(err, errChanged) {
		w.cameUp.Store(true)
		return false
	}
	return err != nil
}

// report saves the progress at each SaveInterval, when e has counted what the other
// Core lacks or an attempt of it ended, and when late samples begin or end to wait. It
// shows the problems of e until ctx ends. It returns true when the copy must start
// again, since the policies do not cover what to holds any more, with what the next
// start needs when it could find that.
func (w *worker) report(
	ctx context.Context,
	there *there,
	to target,
	e *engine.Engine,
) (after *next, changed bool) {
	saves := time.NewTicker(w.cfg.SaveInterval.Duration())
	defer saves.Stop()
	looks := time.NewTicker(reportInterval)
	defer looks.Stop()
	follows := time.NewTicker(w.cfg.FollowInterval.Duration())
	defer follows.Stop()
	retries := time.NewTicker(refusalRetries * w.cfg.FollowInterval.Duration())
	defer retries.Stop()
	counted, owed := false, false
	for {
		select {
		case <-ctx.Done():
			return nil, false
		case <-follows.C:
			if !w.changed.Swap(false) {
				continue
			}
			if to.failure = nil; !w.follow(ctx, there, &to) {
				continue
			}
			w.reporter.compare(ctx)
			// This copy goes on until the next one can start at once.
			after, err := w.ahead(ctx, there, to)
			if ctx.Err() != nil {
				after.close()
				return nil, false
			}
			if err == nil || errors.Is(err, errChanged) {
				return after, true
			}
			to.failure = err
			w.changed.Store(true)
		case <-retries.C:
			after, changed := w.retry(ctx, there, &to)
			if changed && ctx.Err() == nil {
				return after, true
			}
			after.close()
		case <-saves.C:
			to.progress.save(ctx)
		case <-looks.C:
			if w.isOther(ctx, there, to) {
				return nil, true
			}
			s, owes := e.State(), to.progress.owes()
			if s.Counted != counted || owes != owed {
				counted, owed = s.Counted, owes
				to.progress.save(ctx)
			}
			w.reporter.show(
				ctx, to, s, w.ranges.State(to.id.ClusterKey), w.isCurrent(ctx, to),
			)
		}
	}
}
