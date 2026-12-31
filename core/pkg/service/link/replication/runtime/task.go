// Copyright 2026 Synnax Labs, Inc.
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
	"fmt"
	"maps"
	"sync"
	"sync/atomic"
	"time"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/engine"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/ranges"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/remote"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/breaker"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

const (
	// reportInterval is how often a task looks for a problem of its engine.
	reportInterval = time.Second
	// problemAge is how long a problem shows after it was last seen, so that a line
	// that is slow again and again gives one warning.
	problemAge = 30 * telem.Second
	// unitRetries is how many follow intervals go by between two tries to give their
	// units to the copies that refused them. Each try reads every copy.
	unitRetries = 12
)

var (
	// errChanged ends the copy when it must start again: the link leads to another Core
	// than before, that Core was rebuilt, or the sources name other channels.
	errChanged = errors.New("the target or the channels of the copy changed")
	errSelf    = refuse(
		"The link leads back to this Core, so the task copies nothing. " +
			"Choose a link to another Core.",
	)
	errNoSources = refuse("The task names no channels. Add the channels to copy, and " +
		"start it again.")
)

// refusalError is the validation error of a task that cannot copy as it is set up. It
// unwraps to validate.ErrValidation, since a codec does not see a mark.
type refusalError struct{ driver.Failure }

// Unwrap returns the failure that a status shows, and validate.ErrValidation.
func (e refusalError) Unwrap() []error {
	return []error{e.Failure, validate.ErrValidation}
}

// refuse returns a refusalError. The status of the task shows only description, so that
// one says all.
func refuse(description string) error {
	return refusalError{driver.Failure{
		Message: "Cannot copy", Description: description,
	}}
}

// unreadError is the failure of each copy while this Core cannot read, because of err,
// what it knows of the other Cores. Once each copy task is deleted, registry.clear ends
// that.
func unreadError(err error) error {
	return driver.Failure{
		Message: "Cannot read the progress of the copy",
		Description: "This Core cannot read what it knows of the other Cores, so its " +
			"copy tasks copy nothing. Meanwhile, retention rules can delete samples " +
			"here that are not copied yet. To copy again, delete each copy task of " +
			"this Core and make it again. That also copies again what was deleted on " +
			"the other Core. The error is: " + err.Error(),
	}
}

// takenError refuses a second task that copies to the Core with the name there.
func takenError(there, first string) error {
	return refuse(first + " already copies to " + there + ". Add the channels to " +
		"that task, or delete it.")
}

// copyTask copies the stored samples of its sources to the Core of its link.
type copyTask struct {
	*driver.Runner
	factoryCfg FactoryConfig
	task       task.Task
	cfg        Config
	progress   *registry
	ranges     *ranges.Registry
	// copying is the progress of the copy while the task reaches the other Core, and
	// nil while it does not.
	copying atomic.Pointer[progress]
	// changed is set while the task has not looked at the last change of a channel, a
	// folder, or a project.
	changed atomic.Bool
}

func newCopyTask(
	factoryCfg FactoryConfig,
	t task.Task,
	cfg Config,
	progress *registry,
	ranges *ranges.Registry,
) (ct *copyTask, err error) {
	ct = &copyTask{
		factoryCfg: factoryCfg,
		task:       t,
		cfg:        cfg,
		progress:   progress,
		ranges:     ranges,
	}
	ct.Runner, err = driver.NewRunner(driver.RunnerConfig{
		DB:              factoryCfg.DB,
		Status:          factoryCfg.Status,
		Channel:         factoryCfg.Channel,
		Instrumentation: factoryCfg.Instrumentation,
		Task:            t,
		Open:            ct.open,
		Exec:            ct.exec,
	})
	if err != nil {
		return nil, err
	}
	return ct, nil
}

// open refuses only a task without sources, and each task while this Core cannot read
// the progress. What a source names and no task can copy is a warning, since a channel
// can change that way after the deploy, and the others go on. The link can be down at a
// start, so the run reaches the other Core.
func (t *copyTask) open(ctx context.Context) (func(context.Context) error, error) {
	if len(t.cfg.Sources) == 0 {
		return nil, errNoSources
	}
	if err := t.progress.readable(ctx); err != nil {
		return nil, err
	}
	return t.run, nil
}

func (t *copyTask) run(ctx context.Context) error {
	var l link.Link
	if err := t.factoryCfg.Link.NewRetrieve().
		Where(link.MatchKeys(t.cfg.Link)).
		Entry(&l).
		Exec(ctx, t.factoryCfg.DB); err != nil {
		return err
	}
	there := &there{
		Core: remote.NewCore(t.factoryCfg.Link, t.cfg.Link),
		here: t.factoryCfg.ClusterKey,
	}
	defer there.Close()
	defer t.factoryCfg.DB.Observe().OnChange(t.onCommit)()
	var from *next
	for {
		after, err := t.copyTo(ctx, there, l.Name, from)
		if !errors.Is(err, errChanged) {
			after.close()
			return err
		}
		from = after
	}
}

// onCommit marks a change of what the sources can name. It runs in the commit, so it
// only looks at what changed.
func (t *copyTask) onCommit(_ context.Context, c gorp.Commit) {
	for range t.factoryCfg.Channel.Changes(c) {
		t.changed.Store(true)
		return
	}
	for range t.factoryCfg.Group.Changes(c) {
		t.changed.Store(true)
		return
	}
	for range t.factoryCfg.Project.Changes(c) {
		t.changed.Store(true)
		return
	}
}

// target is the Core that a copyTask copies to.
type target struct {
	name     string
	id       remote.Identity
	progress *progress
	// placement is what the start did on the other Core. Its layout is not kept.
	*placement
	// failure is why the start after a change waits.
	failure error
}

// copyTo copies to the Core with name until ctx ends, or returns errChanged. It starts
// from what the copy before it left in from, or else on its own. What it returns is for
// the copy after it, and nil when that one must start on its own.
func (t *copyTask) copyTo(
	ctx context.Context,
	there *there,
	name string,
	from *next,
) (after *next, err error) {
	defer from.close()
	to, err := t.reach(ctx, there, name, from)
	if err != nil || ctx.Err() != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	onChange := func() { cancel(errChanged) }
	defer t.copyRanges(ctx, there, to, onChange)()
	defer t.bringBack(ctx, there, to)()
	t.copying.Store(to.progress)
	defer t.copying.Store(nil)
	e, err := t.newEngine(there, to, from, onChange)
	if err != nil {
		return nil, err
	}
	stop := to.progress.follow(e)
	// The ctx has ended by then, and the progress must still be saved.
	defer stop(context.WithoutCancel(ctx))
	// This one comes before e looks for older samples, and says so.
	to.progress.save(ctx)
	reports, end := signal.WithCancel(
		ctx, signal.WithInstrumentation(t.factoryCfg.Instrumentation),
	)
	reports.Go(func(ctx context.Context) error {
		var changed bool
		if after, changed = t.report(ctx, there, to, e); changed {
			onChange()
		}
		return nil
	}, signal.RecoverWithErrOnPanic())
	err = e.Run(ctx)
	end()
	err = errors.Combine(err, reports.Wait())
	if errors.Is(err, engine.ErrRefused) {
		return after, refusedBy(to.name)
	}
	if errors.Is(context.Cause(ctx), errChanged) {
		return after, errChanged
	}
	return after, err
}

// newEngine returns the engine of one attempt. It calls onChange when the copies on the
// other Core are out of date, so that the start must do its work again.
func (t *copyTask) newEngine(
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
		Instrumentation: t.factoryCfg.Instrumentation,
		Remote:          there,
		Dialed:          from.dialed(),
		Framer:          t.factoryCfg.Framer,
		Channel:         t.factoryCfg.Channel,
		Fills:           to.progress.fills,
		Deletes:         to.progress.deletes,
		KeepsDeleted:    t.cfg.KeepsDeleted,
		Positions:       to.progress.start(),
		Start:           t.cfg.From,
		Name:            t.task.Name,
		Retry:           t.factoryCfg.Retry,
		Copies: func(ctx context.Context) (map[channel.Key]engine.Copy, error) {
			if n := from.take(); n != nil {
				to.progress.findDeleted(n.held.copies)
				to.progress.refuseUnits(n.refusedUnits)
				given.add(n.mirrored)
				return n.copies, nil
			}
			copies, err := t.copiesOf(ctx, there, to, given)
			return copies, restart(err)
		},
		GiveUnits: func(ctx context.Context, units map[channel.Key]uint16) error {
			return restart(t.giveUnits(ctx, there, to, given, units))
		},
	})
}

// refusedBy returns the failure of a copy whose samples the Core with name refused with
// no cause that the copy can find.
func refusedBy(name string) error {
	return driver.Failure{
		Message: "Cannot copy",
		Description: name + " refused samples, but it holds no others at their time. " +
			"This is a fault in Synnax. The samples stay on this Core. Start the task " +
			"again to send them, and report the fault if it comes back.",
	}
}

// copyRanges copies the ranges of this Core until the caller calls stop. It calls
// onChange when the link does not lead to the Core of to any more.
func (t *copyTask) copyRanges(
	ctx context.Context,
	there *there,
	to target,
	onChange func(),
) (stop func()) {
	return t.ranges.Start(ctx, ranges.Target{
		Core: there.Core, Identity: to.id, Task: t.task, Link: t.cfg.Link,
		From: t.cfg.From, OnChange: onChange,
	})
}

// reach makes the copies on the other Core, unless from holds them, and tries again
// until ctx ends or the other Core cannot be the target.
func (t *copyTask) reach(
	ctx context.Context,
	there *there,
	name string,
	from *next,
) (target, error) {
	brk, err := breaker.NewBreaker(
		engine.DefaultConfig.Retry.Override(t.factoryCfg.Retry),
	)
	if err != nil {
		return target{}, err
	}
	for first := true; ; first = false {
		var to target
		if first && from != nil {
			to, err = t.adopt(ctx, from)
		} else {
			to, err = t.prepare(ctx, there, name)
		}
		if err == nil || errors.As(err, new(driver.Failure)) {
			return to, err
		}
		if ctx.Err() == nil {
			t.reportFailure(ctx, name, err)
		}
		if !brk.Wait(ctx) {
			return target{}, nil
		}
	}
}

// prepare makes the copies that the other Core does not have, and gives the others the
// name, data type, and description of their channel.
func (t *copyTask) prepare(
	ctx context.Context,
	there *there,
	name string,
) (target, error) {
	id, err := there.Identity(ctx)
	if err != nil {
		return target{}, err
	}
	if id.ClusterKey == there.here {
		return target{}, errSelf
	}
	to := target{name: name, id: id}
	if to.progress, err = t.progress.claim(
		ctx, id.ClusterKey, t.task, t.cfg, name,
	); err != nil {
		return target{}, err
	}
	p, err := t.factoryCfg.newPlacement(ctx, t.cfg, name)
	if err != nil {
		return target{}, err
	}
	held, err := there.holdings(ctx, id.StoreKey)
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
	}))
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
// link leads to another Core, or that Core was rebuilt.
func (t *copyTask) copiesOf(
	ctx context.Context,
	there *there,
	to target,
	given *givenUnits,
) (map[channel.Key]engine.Copy, error) {
	held, err := to.held(ctx, there)
	if err != nil {
		return nil, err
	}
	to.progress.findDeleted(held)
	copies, channels, refused, err := t.mirrorCopies(ctx, there, to.here, held)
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
func (t *copyTask) mirrorCopies(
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
	channels, refused, err = t.mirrorStored(ctx, there, held, lo.Map(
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
			Every: c.every, Aggregation: c.aggregation,
			Waits: lo.HasKey(refused, c.Key()),
		}
	}
	return copies, channels, refused, nil
}

// mirrorStored gives the copies of the channels with keys the units that this Core
// stores for them now, which can be newer than those of the placement. It returns the
// channels, and why the other Core refused the units of some of them.
func (t *copyTask) mirrorStored(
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
	if err = t.factoryCfg.Channel.NewRetrieve().
		Where(channel.MatchKeys(keys...)).
		SkipMissingKeys().
		Entries(&stored).
		Exec(ctx, t.factoryCfg.DB); err != nil {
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
func (t *copyTask) giveUnits(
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
	channels, refused, err := t.mirrorStored(ctx, there, held, keys)
	if err != nil {
		return err
	}
	if len(refused) > 0 {
		return errChanged
	}
	given.add(channels)
	return nil
}

// reportFailure shows err, which stops the copy to the Core with name until a new try
// works.
func (t *copyTask) reportFailure(ctx context.Context, name string, err error) {
	message := "Cannot copy to " + name
	if link.IsDisconnected(err) {
		err = driver.Warning{
			Message: message,
			Description: "The link to " + name + " is not connected. The copy goes on " +
				"by itself when it is connected again. Settings shows why it is not.",
		}.Degraded()
	}
	t.Report(ctx, message, err)
}

// follow takes over what changed in the channels of the sources, and returns true when
// the copy must start again for it. A new name, description, or unit needs no start.
func (t *copyTask) follow(ctx context.Context, there *there, to *target) bool {
	p, err := t.factoryCfg.newPlacement(ctx, t.cfg, to.name)
	if err != nil || !p.isSame(to.placement) {
		return true
	}
	if p.isNamed(to.placement) {
		to.gone, to.refused = p.gone, p.refused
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

// retryUnits tries again to give their units to the copies that refused them, and
// returns true when one took them. The copy must then start again to send its samples.
func (t *copyTask) retryUnits(ctx context.Context, there *there, to target) bool {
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

// report saves the progress at each SaveInterval, and when e has counted what the other
// Core lacks or an attempt of it ended. It shows the problems of e until ctx ends. It
// returns true when the copy must start again, since the sources do not name what to
// holds any more, with what the next start needs when it could find that.
func (t *copyTask) report(
	ctx context.Context,
	there *there,
	to target,
	e *engine.Engine,
) (after *next, changed bool) {
	saves := time.NewTicker(t.factoryCfg.SaveInterval.Duration())
	defer saves.Stop()
	looks := time.NewTicker(reportInterval)
	defer looks.Stop()
	follows := time.NewTicker(t.factoryCfg.FollowInterval.Duration())
	defer follows.Stop()
	retries := time.NewTicker(unitRetries * t.factoryCfg.FollowInterval.Duration())
	defer retries.Stop()
	counted := false
	for {
		select {
		case <-ctx.Done():
			return nil, false
		case <-follows.C:
			if !t.changed.Swap(false) {
				continue
			}
			if to.failure = nil; !t.follow(ctx, there, &to) {
				continue
			}
			// This copy goes on until the next one can start at once.
			after, err := t.ahead(ctx, there, to)
			if ctx.Err() != nil {
				after.close()
				return nil, false
			}
			if err == nil || errors.Is(err, errChanged) {
				return after, true
			}
			to.failure = err
			t.changed.Store(true)
		case <-retries.C:
			if t.retryUnits(ctx, there, to) && ctx.Err() == nil {
				return nil, true
			}
		case <-saves.C:
			to.progress.save(ctx)
		case <-looks.C:
			s := e.State()
			if s.Counted != counted {
				counted = s.Counted
				to.progress.save(ctx)
			}
			t.show(ctx, to, s)
		}
	}
}

// show writes the warning of the worst problem in s, or clears the warning.
func (t *copyTask) show(ctx context.Context, to target, s engine.State) {
	recent := func(at telem.TimeStamp) bool {
		return at != 0 && telem.Since(at) < problemAge
	}
	warn := func(message, description string) {
		t.Report(ctx, "", driver.Warning{
			Message: message, Description: description,
		}.Degraded())
	}
	refused := t.ranges.Refused(to.id.ClusterKey)
	switch deleted := to.progress.deletedThere(); {
	case s.Err != nil:
		t.reportFailure(ctx, to.name, s.Err)
	case to.failure != nil:
		t.reportFailure(ctx, to.name, to.failure)
	case recent(s.Unsaved):
		warn("The disk of "+to.name+" is full",
			"It stores no more samples. Free space there. The samples wait on this "+
				"Core until then, and are lost there when this Core deletes them "+
				"first.")
	case recent(s.Refused):
		warn("Another writer controls copies on "+to.name,
			"New samples do not show live there until the other writer releases the "+
				"channels. That Core still stores them.")
	case recent(s.Dropped):
		warn("The connection to "+to.name+" is too slow",
			"Live samples are more than 2 s late, so some of them wait and go later. "+
				"Copy fewer channels, or fewer samples of some of them.")
	case len(to.refused) > 0:
		description := to.refused[0]
		if more := len(to.refused) - 1; more > 0 {
			description += " " + count(more, "more channel") + " cannot be copied."
		}
		warn("Cannot copy everything in the task", description+" "+takeOut)
	case len(to.progress.refusals()) > 0:
		warn(refusedUnits(to))
	case to.unlicensed > 0:
		warn(count(to.unlicensed, "channel")+" not copied to "+to.name,
			"The license of "+to.name+" allows no more channels. Copy fewer channels, "+
				"or activate a license there that allows more, and start the task "+
				"again.")
	case len(to.taken) > 0:
		warn(takenMessage(to), takenDescription(to))
	case len(to.gone) > 0:
		warn(countGone(to.gone)+" deleted on this Core",
			"The task copies nothing for what is gone. Take it out of the task.")
	case len(to.here) == 0:
		warn("No channels to copy yet",
			"The task names no channel with stored samples. The copy begins by "+
				"itself when you make one.")
	case deleted > 0:
		warn(countWere(deleted, "channel")+" deleted on "+to.name,
			"The task does not copy them. To copy them again, delete the task and "+
				"make it again.")
	case refused > 0:
		warn(count(refused, "range")+" left out",
			"See the status \""+ranges.Message(to.name)+"\".")
	default:
		t.Report(ctx, "", nil)
	}
}

// refusedUnits returns the message and the description for the channels whose units the
// other Core refused.
func refusedUnits(to target) (message, description string) {
	refused := to.progress.refusals()
	message = count(len(refused), "channel") + " not copied to " + to.name
	for _, c := range to.here {
		if why, ok := refused[c.Key()]; ok {
			return message, fmt.Sprintf(
				"%s refused the units of `%s`: %s. The copy goes on by itself once %s "+
					"takes them.",
				to.name, c.Name, why, to.name,
			)
		}
	}
	return message, ""
}

func takenMessage(to target) string {
	verb := " are"
	if len(to.taken) == 1 {
		verb = " is"
	}
	return count(len(to.taken), "path") + verb + " not free on " + to.name
}

// takenDescription names the first of the taken paths, as one folder can stop hundreds
// of channels.
func takenDescription(to target) string {
	first := to.taken[0]
	text := fmt.Sprintf(
		"`%s` (%s): %s", first.Path, count(len(first.Channels), "channel"),
		first.Reason,
	)
	if more := len(to.taken) - 1; more == 1 {
		text += " 1 more path is in the settings of the task."
	} else if more > 1 {
		text += fmt.Sprintf(" %d more paths are in the settings of the task.", more)
	}
	return text + " Then start the task again."
}
