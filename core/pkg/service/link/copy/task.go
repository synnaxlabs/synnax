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
	"sync/atomic"
	"time"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/link/copy/engine"
	"github.com/synnaxlabs/synnax/pkg/service/link/copy/writer"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/breaker"
	"github.com/synnaxlabs/x/errors"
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
	// than before, or the sources name other channels.
	errChanged = errors.New("the target or the channels of the copy changed")
	errSelf    = refuse("The link leads back to this Core, so the task copies " +
		"nothing. Choose a link to another Core.")
)

// refuse returns the validation error of a task that cannot copy as it is set up. The
// status of the task shows only description, so that one says all.
func refuse(description string) error {
	return errors.Mark(
		driver.Failure{Message: "Cannot copy", Description: description},
		validate.ErrValidation,
	)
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
	// changed is set while the task has not looked at the last change of a channel, a
	// folder, or a project.
	changed atomic.Bool
}

func newCopyTask(
	factoryCfg FactoryConfig,
	t task.Task,
	cfg Config,
	progress *registry,
) (ct *copyTask, err error) {
	ct = &copyTask{factoryCfg: factoryCfg, task: t, cfg: cfg, progress: progress}
	ct.Runner, err = driver.NewRunner(driver.RunnerConfig{
		DB:              factoryCfg.DB,
		Status:          factoryCfg.Status,
		Channel:         factoryCfg.Channel,
		Instrumentation: factoryCfg.Instrumentation,
		Task:            t,
		Open:            ct.open,
	})
	if err != nil {
		return nil, err
	}
	return ct, nil
}

// open refuses sources that cannot be copied. The link can be down at a start, such as
// that of the Core, so the run reaches the other Core.
func (t *copyTask) open(ctx context.Context) (func(context.Context) error, error) {
	if len(t.cfg.Sources) == 0 {
		return nil, refuse("The task names no channels. Add the channels to copy, " +
			"and start it again.")
	}
	if _, err := t.resolve(ctx); err != nil {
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
		link: t.factoryCfg.Link, key: t.cfg.Link, here: t.factoryCfg.ClusterKey,
	}
	defer there.close()
	defer t.factoryCfg.DB.Observe().OnChange(t.onCommit)()
	for {
		if err := t.copyTo(ctx, there, l.Name); !errors.Is(err, errChanged) {
			return err
		}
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
	cluster  uuid.UUID
	progress *progress
	// found is what the copy started with.
	found
}

// copyTo copies to the Core with name until ctx ends, or returns errChanged.
func (t *copyTask) copyTo(ctx context.Context, there *there, name string) error {
	to, err := t.reach(ctx, there, name)
	if err != nil || ctx.Err() != nil {
		return err
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	e, err := engine.New(engine.Config{
		Instrumentation: t.factoryCfg.Instrumentation,
		Remote:          there,
		Framer:          t.factoryCfg.Framer,
		Channel:         t.factoryCfg.Channel,
		Fills:           to.progress.fills,
		Deletes:         to.progress.deletes,
		Positions:       to.progress.start(),
		Name:            t.task.Name,
		Retry:           t.factoryCfg.Retry,
		Copies: func(ctx context.Context) (map[channel.Key]writer.Copy, error) {
			copies, err := t.copiesOf(ctx, there, to)
			if errors.Is(err, errChanged) {
				cancel(err)
			}
			return copies, err
		},
	})
	if err != nil {
		return err
	}
	stop := to.progress.follow(e)
	// The ctx has ended by then, and the progress must still be saved.
	defer stop(context.WithoutCancel(ctx))
	reports, end := signal.WithCancel(
		ctx, signal.WithInstrumentation(t.factoryCfg.Instrumentation),
	)
	reports.Go(func(ctx context.Context) error {
		if t.report(ctx, to, e) {
			cancel(errChanged)
		}
		return nil
	}, signal.RecoverWithErrOnPanic())
	err = e.Run(ctx)
	end()
	err = errors.Combine(err, reports.Wait())
	if errors.Is(context.Cause(ctx), errChanged) {
		return errChanged
	}
	if errors.Is(err, engine.ErrRefused) {
		return driver.Failure{
			Message: "Cannot copy",
			Description: to.name + " refused samples, but it holds no others at " +
				"their time. This is a fault in Synnax. The samples stay on this " +
				"Core. Start the task again to send them, and report the fault if " +
				"it comes back.",
		}
	}
	return err
}

// reach makes the copies on the other Core, and tries again until ctx ends or the other
// Core cannot be the target.
func (t *copyTask) reach(
	ctx context.Context,
	there *there,
	name string,
) (target, error) {
	brk, err := breaker.NewBreaker(
		engine.DefaultConfig.Retry.Override(t.factoryCfg.Retry),
	)
	if err != nil {
		return target{}, err
	}
	for {
		to, err := t.prepare(ctx, there, name)
		if err == nil || errors.As(err, new(driver.Failure)) {
			return to, err
		}
		if ctx.Err() == nil {
			t.Report(ctx, "Cannot copy to "+name, err)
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
	cluster, err := there.cluster(ctx)
	if err != nil {
		return target{}, err
	}
	if cluster == there.here {
		return target{}, errSelf
	}
	to := target{name: name, cluster: cluster}
	if to.progress, err = t.progress.claim(
		ctx, cluster, t.task, t.cfg, name,
	); err != nil {
		return target{}, err
	}
	if to.found, err = t.resolve(ctx); err != nil {
		return target{}, err
	}
	copies, err := there.copies(ctx)
	if err != nil {
		return target{}, err
	}
	added := to.progress.know(to.copied, to.stored)
	missing := lo.Reject(added, func(c copied, _ int) bool {
		_, ok := copies[c.Key()]
		return ok
	})
	if len(missing) > 0 {
		places, err := t.places(ctx, there, missing)
		if err != nil {
			return target{}, err
		}
		if err = there.create(ctx, places); err != nil {
			return target{}, err
		}
	}
	if err = there.update(ctx, to.copied, copies); err != nil {
		return target{}, err
	}
	// The copies come first: a channel of the progress with no copy counts as deleted.
	to.progress.add(added)
	return to, nil
}

// resolve returns what the sources of the task name now.
func (t *copyTask) resolve(ctx context.Context) (f found, err error) {
	err = t.factoryCfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		var err error
		if f.copied, f.stored, err = resolve(
			ctx,
			snap,
			t.factoryCfg.Channel,
			t.factoryCfg.ClusterKey,
			t.cfg.Sources,
		); err != nil {
			return err
		}
		f.gone, err = t.factoryCfg.goneItems(ctx, snap, t.cfg.Sources, f.stored)
		return err
	})
	return f, err
}

// places returns where the copies of missing go.
func (t *copyTask) places(
	ctx context.Context,
	there *there,
	missing []copied,
) ([]place, error) {
	name, _, err := t.factoryCfg.Core.Name(ctx, t.factoryCfg.DB)
	if err != nil {
		return nil, err
	}
	var projects []project.Project
	if err := t.factoryCfg.Project.NewRetrieve().
		Entries(&projects).
		Exec(ctx, t.factoryCfg.DB); err != nil {
		return nil, err
	}
	names := lo.SliceToMap(projects, func(p project.Project) (project.Key, string) {
		return p.Key, p.Name
	})
	return lo.Map(missing, func(c copied, _ int) place {
		return there.placeOf(c, name, names[c.path.Project])
	}), nil
}

// copiesOf returns the copies that the Core of to holds now. It returns errChanged when
// the link leads to another Core.
func (t *copyTask) copiesOf(
	ctx context.Context,
	there *there,
	to target,
) (map[channel.Key]writer.Copy, error) {
	cluster, err := there.cluster(ctx)
	if err != nil {
		return nil, err
	}
	if cluster != to.cluster {
		return nil, errChanged
	}
	held, err := there.copies(ctx)
	if err != nil {
		return nil, err
	}
	to.progress.findDeleted(held)
	copies := make(map[channel.Key]writer.Copy, len(to.copied))
	for _, c := range to.copied {
		if there, ok := held[c.Key()]; ok {
			copies[c.Key()] = writer.Copy{
				Key: there.Key, DataType: c.DataType, Every: c.every,
			}
		}
	}
	return copies, nil
}

// report saves the progress and shows the problems of e until ctx ends. It returns true
// when the copy must start again, since the sources do not name what to holds any more.
func (t *copyTask) report(
	ctx context.Context,
	to target,
	e *engine.Engine,
) (changed bool) {
	saves := time.NewTicker(t.factoryCfg.SaveInterval.Duration())
	defer saves.Stop()
	looks := time.NewTicker(reportInterval)
	defer looks.Stop()
	follows := time.NewTicker(t.factoryCfg.FollowInterval.Duration())
	defer follows.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-follows.C:
			if !t.changed.Swap(false) {
				continue
			}
			// The next start shows an error, or that a source cannot be copied.
			if now, err := t.resolve(ctx); err != nil || !now.equal(to.found) {
				return true
			}
		case <-saves.C:
			to.progress.save(ctx)
		case <-looks.C:
			t.show(ctx, to, e.State())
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
	switch deleted := to.progress.deletedThere(); {
	case s.Err != nil:
		t.Report(ctx, "Cannot copy to "+to.name, s.Err)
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
	case len(to.gone) > 0:
		warn(countGone(to.gone)+" deleted on this Core",
			"The task copies nothing for what is gone. Take it out of the task.")
	case len(to.copied) == 0:
		warn("No channels to copy yet",
			"The task names no channel with stored samples. Start the task again "+
				"after you make one.")
	case deleted > 0:
		warn(countWere(deleted, "channel")+" deleted on "+to.name,
			"The task does not copy them. To copy them again, stop the task, delete "+
				"its status \""+progressMessage(to.name)+"\", and start the task.")
	default:
		t.Report(ctx, "", nil)
	}
}
