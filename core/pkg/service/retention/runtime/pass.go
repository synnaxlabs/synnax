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
	"maps"
	"reflect"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/retention"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
)

const (
	// interval is the time between two passes.
	interval = telem.Hour
	// deleteSize is the most channels that one delete takes, so that a delete never
	// holds up a writer for long.
	deleteSize = 500
)

// Run makes a pass at once and then each hour until ctx ends, then returns nil. A pass
// that fails logs its error, and the next one tries again.
func (s *Service) Run(ctx context.Context) error {
	for {
		if err := s.pass(ctx); err != nil && ctx.Err() == nil {
			s.cfg.L.Error("failed to delete old telemetry", zap.Error(err))
		}
		due := make(chan struct{})
		timer := s.cfg.Clock.RunAt(
			s.cfg.Clock.Now().Add(interval.Duration()),
			func() { close(due) },
		)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-due:
		}
	}
}

// plan is what a pass works out for one rule.
type plan struct {
	rule     retention.Rule
	coverage retention.Coverage
	// channels are the channels that the rule applies to, without those that already
	// lost deletes.
	channels channel.Keys
	// due is the time before which data is older than the base time of the rule.
	due telem.TimeStamp
	// deletes is the time to delete, without the stretches that hold no data.
	deletes []telem.TimeRange
	// size is the disk space of the samples in deletes.
	size telem.Size
	// lost is the disk space of the samples that the rule deletes within
	// retention.Grace: those that only lost time still keeps, and those of the channels
	// that are new to a rule that has started.
	lost telem.Size
	// heldUntil is when a delete that is too large may start, or zero when it may now.
	heldUntil telem.TimeStamp
	// err is the error that ended the work of the pass for the rule.
	err error
}

// started reports whether the rule deletes at now.
func (p plan) started(now telem.TimeStamp) bool { return p.coverage.Starts <= now }

// byAge returns the channels that have been under the rule for retention.Grace at now,
// and those that are new to it.
func (p plan) byAge(now telem.TimeStamp) (settled, added channel.Keys) {
	return lo.FilterReject(p.channels, func(k channel.Key, _ int) bool {
		return p.coverage.Channels[k].Add(retention.Grace) <= now
	})
}

// pass applies each stored rule once.
func (s *Service) pass(ctx context.Context) error {
	now := telem.NewTimeStamp(s.cfg.Clock.Now())
	plans, err := s.plan(ctx, now)
	if err != nil {
		return err
	}
	s.forget(plans)
	tooLarge, err := s.tooLarge(ctx, plans)
	if err != nil {
		return err
	}
	var (
		// The size of a rule that failed is not known.
		allSized = lo.EveryBy(plans, func(p plan) bool { return p.err == nil })
		needs    []Need
		needsErr error
	)
	if !s.cfg.DiskFull() && lo.SomeBy(plans, func(p plan) bool {
		return p.err == nil && p.started(now) && len(p.deletes) > 0
	}) {
		needs, needsErr = s.cfg.Needs(ctx)
	}
	for _, p := range plans {
		res := result{plan: p}
		if res.err == nil {
			if err = s.hold(ctx, &res.plan, tooLarge, allSized, now); err != nil {
				return err
			}
			if res.started(now) && res.heldUntil == 0 && len(res.deletes) > 0 {
				// A pass that cannot tell what still needs data deletes none.
				if res.err = needsErr; res.err == nil {
					s.delete(ctx, &res, needs, now)
				}
			}
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		if err = s.report(ctx, res, now); err != nil {
			return err
		}
	}
	return nil
}

// plan updates the stored coverage of each rule and works out what each one deletes.
func (s *Service) plan(ctx context.Context, now telem.TimeStamp) ([]plan, error) {
	var plans []plan
	if err := s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		var rules []retention.Rule
		if err := s.cfg.Retention.NewRetrieve().
			Entries(&rules).
			Exec(ctx, snap); err != nil || len(rules) == 0 {
			return err
		}
		of, err := s.channelsOf(ctx, snap, rules)
		if err != nil {
			return err
		}
		soon := lo.Max(lo.Map(rules, func(r retention.Rule, _ int) telem.TimeStamp {
			return limitAt(r.Keep, now.Add(retention.Grace))
		}))
		ranges, err := s.rangesBefore(ctx, snap, soon)
		if err != nil {
			return err
		}
		plans = make([]plan, len(rules))
		for i, r := range rules {
			prev, err := s.cfg.Retention.Coverage(ctx, snap, r.Key)
			if err != nil {
				return err
			}
			plans[i] = plan{
				rule:     r,
				coverage: advance(prev, r, of[r.Key], ranges, now),
				channels: of[r.Key],
				due:      limitAt(r.Keep, now),
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}
	stored := plans[:0]
	for _, p := range plans {
		exists, err := s.save(ctx, &p)
		if err != nil {
			return nil, err
		}
		if !exists {
			continue
		}
		p.err = s.measure(ctx, &p, now)
		stored = append(stored, p)
	}
	return stored, nil
}

// save stores the coverage of p, and reports whether the rule still exists.
func (s *Service) save(ctx context.Context, p *plan) (exists bool, err error) {
	err = s.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		if exists, err = s.cfg.Retention.NewRetrieve().
			Where(retention.MatchKeys(p.rule.Key)).
			Exists(ctx, tx); err != nil || !exists {
			return err
		}
		p.coverage, err = s.cfg.Retention.NewWriter(tx).SetCoverage(ctx, p.coverage)
		return err
	})
	return exists, err
}

// measure sets what p deletes and its size, and the size of what p has lost at now.
func (s *Service) measure(ctx context.Context, p *plan, now telem.TimeStamp) error {
	if p.due == telem.TimeStampMin || len(p.channels) == 0 {
		return nil
	}
	var (
		whole      = telem.TimeStampMin.Range(p.due)
		kept, lost = keptBefore(p.coverage, p.due)
		stretches  = telem.SubtractTimeRanges([]telem.TimeRange{whole}, kept)
	)
	preview, err := s.cfg.Framer.PreviewDelete(
		ctx, p.channels, whole, nil, slices.Concat(stretches, lost),
	)
	if err != nil {
		return err
	}
	for i, size := range preview.Inside[:len(stretches)] {
		if size > 0 {
			p.deletes = append(p.deletes, stretches[i])
			p.size += size
		}
	}
	p.lost = lo.Sum(preview.Inside[len(stretches):])
	_, added := p.byAge(now)
	if p.started(now) && len(p.deletes) > 0 && len(added) > 0 {
		if preview, err = s.cfg.Framer.PreviewDelete(
			ctx, added, whole, kept, nil,
		); err != nil {
			return err
		}
		p.lost += preview.Size
	}
	if r := s.recent[p.rule.Key]; slices.Equal(r.deletes, p.deletes) {
		p.channels = lo.Reject(p.channels, func(k channel.Key, _ int) bool {
			return r.done.Contains(k)
		})
		if len(p.channels) == 0 {
			p.deletes, p.size = nil, 0
		}
	}
	return nil
}

// tooLarge reports whether the rules together delete more than half of all stored data.
// A rule that has not started counts, so that both of its waits pass together.
func (s *Service) tooLarge(ctx context.Context, plans []plan) (bool, error) {
	size := lo.SumBy(plans, func(p plan) telem.Size { return p.size })
	if size == 0 {
		return false, nil
	}
	var channels []channel.Channel
	if err := s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		return s.cfg.Channel.NewRetrieve().
			Where(channel.MatchVirtual(false)).
			Entries(&channels).
			Exec(ctx, snap)
	}); err != nil {
		return false, err
	}
	usage, err := s.cfg.Framer.DiskUsage(ctx, channel.KeysFromChannels(channels))
	if err != nil {
		return false, err
	}
	total := usage.Clocks.Size
	for _, u := range usage.Channels {
		total += u.Size
	}
	return 2*size > total, nil
}

// hold sets how long p waits because the rules together delete too much, and stores it.
// Only a pass that sized every rule can end a wait early.
func (s *Service) hold(
	ctx context.Context,
	p *plan,
	tooLarge, allSized bool,
	now telem.TimeStamp,
) error {
	var (
		held  = p.coverage.Held
		waits = held != nil && held.Add(retention.Grace) > now
	)
	switch {
	case len(p.deletes) == 0, !tooLarge && (allSized || !waits):
		p.coverage.Held = nil
	case tooLarge && held == nil:
		p.coverage.Held = &now
	}
	if lo.FromPtr(held) != lo.FromPtr(p.coverage.Held) {
		if _, err := s.save(ctx, p); err != nil {
			return err
		}
	}
	// The record keeps held until nothing is left to delete, so that a pass that fails
	// halfway does not wait again.
	if p.coverage.Held != nil {
		if until := p.coverage.Held.Add(retention.Grace); until > now {
			p.heldUntil = until
		}
	}
	return nil
}

// recent is what the last passes did for a rule. A restart loses it.
type recent struct {
	// deletes is the time that the channels in done lost in full. What such a delete
	// leaves, such as the newest sample of a recording, would else be deleted again in
	// each pass.
	deletes []telem.TimeRange
	done    set.Set[channel.Key]
	// last is the last delete that took samples.
	last deletion
	// status is the last status.
	status status.Status[any]
}

// deletion is a delete that took samples.
type deletion struct {
	size   telem.Size
	before telem.TimeStamp
	at     telem.TimeStamp
}

// result is what a pass did for one rule.
type result struct {
	plan
	// deleted is the disk space of the samples that the pass deleted.
	deleted telem.Size
	// waitsFor names each Need that kept time back.
	waitsFor []string
	// refused holds the error of each channel that refused its delete.
	refused []error
}

// delete deletes what the plan of res deletes in the channels that have been under the
// rule for retention.Grace, and sets the result.
func (s *Service) delete(
	ctx context.Context,
	res *result,
	needs []Need,
	now telem.TimeStamp,
) {
	r := s.recent[res.rule.Key]
	if !slices.Equal(r.deletes, res.deletes) {
		r.deletes, r.done = res.deletes, set.New[channel.Key]()
	}
	keys, _ := res.byAge(now)
	res.err = s.deleteAll(ctx, res, keys, needs, r.done, now)
	if res.deleted > 0 {
		r.last = deletion{size: res.deleted, before: res.due, at: now}
		s.cfg.L.Info(
			"deleted telemetry by a retention rule",
			zap.Stringer("rule", res.rule.Key),
			zap.Int("channels", len(keys)-len(res.refused)),
			zap.Stringer("before", res.due),
			zap.Int("time_ranges", len(res.deletes)),
			zap.Stringer("size", res.deleted),
		)
	}
	s.recent[res.rule.Key] = r
}

// deleteAll deletes from keys, and adds each channel that lost all that the rule
// deletes to done.
func (s *Service) deleteAll(
	ctx context.Context,
	res *result,
	keys channel.Keys,
	needs []Need,
	done set.Set[channel.Key],
	now telem.TimeStamp,
) error {
	for _, b := range split(keys, res.deletes, needs) {
		waitsFor, err := s.waitsFor(ctx, b, res.deletes)
		if err != nil {
			return err
		}
		res.waitsFor = lo.Uniq(append(res.waitsFor, waitsFor...))
		for _, chunk := range lo.Chunk(b.channels, deleteSize) {
			chunk, deletes, err := s.left(ctx, res.plan, chunk, b.deletes, now)
			if err != nil {
				return err
			}
			if len(deletes) == 0 {
				continue
			}
			deleted, err := s.deleteChunk(ctx, res, chunk, deletes)
			if err != nil {
				return err
			}
			if slices.Equal(deletes, res.deletes) {
				done.Add(deleted...)
			}
		}
	}
	return nil
}

// waitsFor names what holds back samples of b in deletes. A need for time with no
// samples, such as that after the last sample of an idle channel, holds back none.
func (s *Service) waitsFor(
	ctx context.Context,
	b batch,
	deletes []telem.TimeRange,
) ([]string, error) {
	held := telem.SubtractTimeRanges(deletes, b.deletes)
	if len(held) == 0 {
		return nil, nil
	}
	whole := deletes[0].Start.Range(deletes[len(deletes)-1].End)
	preview, err := s.cfg.Framer.PreviewDelete(ctx, b.channels, whole, nil, held)
	if err != nil || lo.Sum(preview.Inside) == 0 {
		return nil, err
	}
	return b.waitsFor, nil
}

// deleteChunk deletes the times deletes of keys and returns the channels that lost
// them. It leaves out each channel that refuses the delete.
func (s *Service) deleteChunk(
	ctx context.Context,
	res *result,
	keys channel.Keys,
	deletes []telem.TimeRange,
) (channel.Keys, error) {
	var (
		whole = deletes[0].Start.Range(deletes[len(deletes)-1].End)
		keep  = telem.SubtractTimeRanges([]telem.TimeRange{whole}, deletes)
	)
	for len(keys) > 0 {
		preview, err := s.cfg.Framer.PreviewDelete(ctx, keys, whole, keep, nil)
		if err != nil {
			return nil, err
		}
		err = s.cfg.Framer.ExpireTimeRange(ctx, keys, whole, keep...)
		if err == nil {
			res.deleted += preview.Size
			return keys, nil
		}
		key, ok := channel.ErrorKey(err)
		if !ok || !slices.Contains(keys, key) {
			return nil, err
		}
		res.refused = append(res.refused, err)
		keys = lo.Without(keys, key)
	}
	return nil, nil
}

// left returns the channels of keys that the rule of p still applies to, and the part
// of deletes that it still deletes. A person can change the rule, a nearer rule, a
// range, or the folder of a channel while a long pass works.
func (s *Service) left(
	ctx context.Context,
	p plan,
	keys channel.Keys,
	deletes []telem.TimeRange,
	now telem.TimeStamp,
) (channels channel.Keys, left []telem.TimeRange, err error) {
	err = s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		var found []channel.Channel
		if err := s.cfg.Channel.NewRetrieve().
			Where(channel.MatchKeys(keys...)).
			Entries(&found).
			SkipMissingKeys().
			Exec(ctx, snap); err != nil {
			return err
		}
		applied, err := s.appliedTo(ctx, snap, found)
		if err != nil {
			return err
		}
		a, ok := lo.Find(applied, func(a Applied) bool {
			return a.Rule.Key == p.rule.Key
		})
		if !ok || !reflect.DeepEqual(a.Rule, p.rule) {
			return nil
		}
		c, err := s.cfg.Retention.Coverage(ctx, snap, p.rule.Key)
		if err != nil || c.Starts > now {
			return err
		}
		ranges, err := s.rangesBefore(ctx, snap, p.due)
		channels = a.Channels
		left = telem.SubtractTimeRanges(deletes, keptAt(p.rule, now, p.due, ranges))
		return err
	})
	return channels, left, err
}

// forget drops what the service remembers of the rules that are not in plans.
func (s *Service) forget(plans []plan) {
	keys := lo.Map(plans, func(p plan, _ int) retention.Key { return p.rule.Key })
	maps.DeleteFunc(s.recent, func(k retention.Key, _ recent) bool {
		return !slices.Contains(keys, k)
	})
}

// rangesBefore returns each range that starts before due.
func (s *Service) rangesBefore(
	ctx context.Context,
	snap gorp.Snapshot,
	due telem.TimeStamp,
) ([]ranger.Range, error) {
	if due == telem.TimeStampMin {
		return nil, nil
	}
	var ranges []ranger.Range
	err := s.cfg.Ranger.NewRetrieve().
		Where(ranger.MatchOverlaps(telem.TimeStampMin.Range(due))).
		Entries(&ranges).
		Exec(ctx, snap)
	return ranges, err
}
