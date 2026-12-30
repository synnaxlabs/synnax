// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package copy

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/link/copy/engine"
	"github.com/synnaxlabs/synnax/pkg/service/link/copy/ranges"
	"github.com/synnaxlabs/synnax/pkg/service/link/copy/remote"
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

// open refuses only a task without sources. What a source names and no task can copy is
// a warning, since a channel can change that way after the deploy, and the others go
// on. The link can be down at a start, so the run reaches the other Core.
func (t *copyTask) open(context.Context) (func(context.Context) error, error) {
	if len(t.cfg.Sources) == 0 {
		return nil, errNoSources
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
	defer t.copyRanges(ctx, there, to, func() { cancel(errChanged) })()
	defer t.bringBack(ctx, there, to)()
	t.copying.Store(to.progress)
	defer t.copying.Store(nil)
	e, err := engine.New(engine.Config{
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
			if held := from.takeCopies(); held != nil {
				to.progress.findDeleted(held)
				return to.copies(held), nil
			}
			copies, err := t.copiesOf(ctx, there, to)
			if errors.Is(err, errChanged) {
				cancel(err)
			}
			return copies, err
		},
	})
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
			cancel(errChanged)
		}
		return nil
	}, signal.RecoverWithErrOnPanic())
	err = e.Run(ctx)
	end()
	err = errors.Combine(err, reports.Wait())
	if errors.Is(err, engine.ErrRefused) {
		return after, driver.Failure{
			Message: "Cannot copy",
			Description: to.name + " refused samples, but it holds no others at " +
				"their time. This is a fault in Synnax. The samples stay on this " +
				"Core. Start the task again to send them, and report the fault if " +
				"it comes back.",
		}
	}
	if errors.Is(context.Cause(ctx), errChanged) {
		return after, errChanged
	}
	return after, err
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
		Core: there.Core, Identity: to.id, Name: to.name, Task: t.task,
		Link: t.cfg.Link, From: t.cfg.From, OnChange: onChange,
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

// copiesOf returns the copies that the Core of to holds now. It returns errChanged when
// the link leads to another Core, or that Core was rebuilt.
func (t *copyTask) copiesOf(
	ctx context.Context,
	there *there,
	to target,
) (map[channel.Key]engine.Copy, error) {
	held, err := to.held(ctx, there)
	if err != nil {
		return nil, err
	}
	to.progress.findDeleted(held)
	return to.copies(held), nil
}

// copies returns the copies of the channels of t in held, those on the other Core.
func (t target) copies(held map[channel.Key]thereChannel) map[channel.Key]engine.Copy {
	copies := make(map[channel.Key]engine.Copy, len(t.here))
	for _, c := range t.here {
		if there, ok := held[c.Key()]; ok {
			copies[c.Key()] = engine.Copy{
				Key: there.Key, DataType: c.DataType, Every: c.every,
				Aggregation: c.aggregation,
			}
		}
	}
	return copies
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
// the copy must start again for it. A new name or description needs no start.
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
	p.unlicensed, p.layout = to.unlicensed, nil
	to.placement = p
	return false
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
			"The task does not copy them. To copy them again, stop the task, delete "+
				"its status \""+progressMessage(to.name)+"\", and start the task.")
	case refused > 0:
		warn(count(refused, "range")+" left out",
			"See the status \""+ranges.Message(to.name)+"\".")
	default:
		t.Report(ctx, "", nil)
	}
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
