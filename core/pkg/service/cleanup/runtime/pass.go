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
	"github.com/synnaxlabs/synnax/pkg/service/cleanup"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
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
			s.cfg.L.Error("failed to clean up telemetry", zap.Error(err))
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
	rule     cleanup.Rule
	coverage cleanup.Coverage
	// channels are the channels that the rule applies to, without those that already
	// lost deletes.
	channels channel.Keys
	// due is the time before which data is older than the base time of the rule.
	due telem.TimeStamp
	// deletes is the time to delete, without the stretches that hold no data.
	deletes []telem.TimeRange
	// size is the disk space of the samples in deletes.
	size telem.Size
	// lost is the disk space of the samples that only lost time still keeps.
	lost telem.Size
	// heldUntil is when a delete that is too large may start, or zero when it may now.
	heldUntil telem.TimeStamp
}

// started reports whether the rule deletes at now.
func (p plan) started(now telem.TimeStamp) bool { return p.coverage.Starts <= now }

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
	var needs []Need
	if !s.cfg.DiskFull() {
		if needs, err = s.cfg.Needs(ctx); err != nil {
			return err
		}
	}
	for _, p := range plans {
		if err = s.hold(ctx, &p, tooLarge, now); err != nil {
			return err
		}
		res := result{plan: p}
		if p.started(now) && p.heldUntil == 0 && len(p.deletes) > 0 {
			s.delete(ctx, &res, needs, now)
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
		var rules []cleanup.Rule
		if err := s.cfg.Cleanup.NewRetrieve().
			Entries(&rules).
			Exec(ctx, snap); err != nil || len(rules) == 0 {
			return err
		}
		of, err := s.channelsOf(ctx, snap, rules)
		if err != nil {
			return err
		}
		soon := lo.Max(lo.Map(rules, func(r cleanup.Rule, _ int) telem.TimeStamp {
			return limitAt(r.Keep, now.Add(cleanup.Grace))
		}))
		ranges, err := s.rangesBefore(ctx, snap, soon)
		if err != nil {
			return err
		}
		plans = make([]plan, len(rules))
		for i, r := range rules {
			prev, err := s.cfg.Cleanup.Coverage(ctx, snap, r.Key)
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
	kept := plans[:0]
	for _, p := range plans {
		exists, err := s.save(ctx, &p)
		if err != nil {
			return nil, err
		}
		if !exists {
			continue
		}
		if err = s.measure(ctx, &p); err != nil {
			return nil, err
		}
		kept = append(kept, p)
	}
	return kept, nil
}

// save stores the coverage of p, and reports whether the rule still exists.
func (s *Service) save(ctx context.Context, p *plan) (exists bool, err error) {
	err = s.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		if exists, err = s.cfg.Cleanup.NewRetrieve().
			Where(cleanup.MatchKeys(p.rule.Key)).
			Exists(ctx, tx); err != nil || !exists {
			return err
		}
		p.coverage, err = s.cfg.Cleanup.NewWriter(tx).SetCoverage(ctx, p.coverage)
		return err
	})
	return exists, err
}

// measure sets what p deletes and its size.
func (s *Service) measure(ctx context.Context, p *plan) error {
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
	if m := s.memory[p.rule.Key]; slices.Equal(m.deletes, p.deletes) {
		p.channels = lo.Reject(p.channels, func(k channel.Key, _ int) bool {
			return m.done.Contains(k)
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
func (s *Service) hold(
	ctx context.Context,
	p *plan,
	tooLarge bool,
	now telem.TimeStamp,
) error {
	held := p.coverage.Held
	switch {
	case !tooLarge || len(p.deletes) == 0:
		p.coverage.Held = nil
	case held == nil:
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
		if until := p.coverage.Held.Add(cleanup.Grace); until > now {
			p.heldUntil = until
		}
	}
	return nil
}

// memory is what the service remembers of a rule between passes. A restart loses it.
type memory struct {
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
	// err is the error that ended the delete.
	err error
}

// delete deletes what the plan of res deletes in the channels that have been under the
// rule for cleanup.Grace, and sets the result.
func (s *Service) delete(
	ctx context.Context,
	res *result,
	needs []Need,
	now telem.TimeStamp,
) {
	m := s.memory[res.rule.Key]
	if !slices.Equal(m.deletes, res.deletes) {
		m.deletes, m.done = res.deletes, set.New[channel.Key]()
	}
	keys := lo.Filter(res.channels, func(k channel.Key, _ int) bool {
		return res.coverage.Channels[k].Add(cleanup.Grace) <= now
	})
	res.err = s.deleteAll(ctx, res, keys, needs, m.done, now)
	if res.deleted > 0 {
		m.last = deletion{size: res.deleted, before: res.due, at: now}
		s.cfg.L.Info(
			"deleted telemetry by a cleanup rule",
			zap.Stringer("rule", res.rule.Key),
			zap.Int("channels", len(keys)-len(res.refused)),
			zap.Stringer("before", res.due),
			zap.Int("time_ranges", len(res.deletes)),
			zap.Stringer("size", res.deleted),
		)
	}
	s.memory[res.rule.Key] = m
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
		res.waitsFor = lo.Uniq(append(res.waitsFor, b.waitsFor...))
		for _, chunk := range lo.Chunk(b.channels, deleteSize) {
			deletes, err := s.left(ctx, res.plan, b.deletes, now)
			if err != nil {
				return err
			}
			if len(deletes) == 0 {
				break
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
		err = s.cfg.Framer.DeleteTimeRange(ctx, keys, whole, keep...)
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

// left returns the part of deletes that the rule of p still deletes. A person can
// change
// the rule, a range, or a label while a long pass works.
func (s *Service) left(
	ctx context.Context,
	p plan,
	deletes []telem.TimeRange,
	now telem.TimeStamp,
) (left []telem.TimeRange, err error) {
	err = s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		var rules []cleanup.Rule
		if err := s.cfg.Cleanup.NewRetrieve().
			Where(cleanup.MatchKeys(p.rule.Key)).
			Entries(&rules).
			SkipMissingKeys().
			Exec(ctx, snap); err != nil || len(rules) == 0 ||
			!reflect.DeepEqual(rules[0], p.rule) {
			return err
		}
		c, err := s.cfg.Cleanup.Coverage(ctx, snap, p.rule.Key)
		if err != nil || c.Starts > now {
			return err
		}
		ranges, err := s.rangesBefore(ctx, snap, p.due)
		left = telem.SubtractTimeRanges(deletes, keptAt(p.rule, now, p.due, ranges))
		return err
	})
	return left, err
}

// forget drops what the service remembers of the rules that are not in plans.
func (s *Service) forget(plans []plan) {
	keys := lo.Map(plans, func(p plan, _ int) cleanup.Key { return p.rule.Key })
	maps.DeleteFunc(s.memory, func(k cleanup.Key, _ memory) bool {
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
