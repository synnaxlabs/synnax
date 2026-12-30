// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ranges

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/breaker"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
)

const (
	// passSize is how many ranges one pass sends, and how many the walk reads at once.
	passSize = 500
	// namedRefusals is how many refused ranges the status names.
	namedRefusals = 5
)

// batch holds the ranges that a pass sends.
type batch struct{ added, changed set.Set[ranger.Key] }

// refusal says why the other Core does not take a range.
type refusal struct{ name, reason string }

// progress is how far the ranges to one other Core have got. It ends with its task. It
// is safe for concurrent use.
type progress struct {
	cfg      Config
	memories *gorp.Table[uuid.UUID, *Memory]
	there    uuid.UUID
	// saves tells the registry to save. wake tells work that there is more to send.
	saves, wake chan struct{}
	// saveMu keeps the saves in order. A holder can take mu, never the reverse.
	saveMu sync.Mutex
	// mu guards the fields below. A commit waits for it, so no holder does I/O.
	mu sync.Mutex
	// task is the zero key while no task copies to the other Core.
	task           task.Key
	link           link.Key
	store          string
	start          telem.TimeStamp
	walked         *ranger.Key
	sent           set.Set[ranger.Key]
	added, changed set.Set[ranger.Key]
	// sending is taken out of added and changed until its pass ends.
	sending *batch
	// doubted holds the ranges that the other Core refused once. What a person changes
	// there during a pass can cause that, so they go again.
	doubted set.Set[ranger.Key]
	// refused holds the ranges that wait for a change here or for the next start.
	refused map[ranger.Key]refusal
	// problem is why the last pass failed.
	problem string
	// stored is true while the table holds the progress.
	stored bool
	// unsaved is true while a change waits for a save.
	unsaved bool
}

func newProgress(
	cfg Config,
	memories *gorp.Table[uuid.UUID, *Memory],
	there uuid.UUID,
	saves chan struct{},
) *progress {
	p := &progress{
		cfg:      cfg,
		memories: memories,
		there:    there,
		saves:    saves,
		wake:     make(chan struct{}, 1),
	}
	p.forgetLocked()
	return p
}

// load replaces the progress with the saved one.
func (p *progress) load(m Memory) {
	p.task, p.link, p.store = m.Task, m.Link, m.Store
	p.start, p.walked = m.Start, m.Walked
	p.sent, p.added = set.New(m.Sent...), set.New(m.Added...)
	p.changed = set.New(m.Changed...)
	p.stored = true
	// The first save ends the progress when its task is gone.
	p.markLocked()
}

// forgetLocked makes the progress hold nothing. p.mu must be held.
func (p *progress) forgetLocked() {
	p.task, p.link, p.store = task.Key{}, link.Key{}, ""
	p.start, p.walked = 0, nil
	p.sent, p.added = make(set.Set[ranger.Key]), make(set.Set[ranger.Key])
	p.changed = make(set.Set[ranger.Key])
	p.doubted, p.refused = make(set.Set[ranger.Key]), make(map[ranger.Key]refusal)
	p.sending, p.problem = nil, ""
}

// markLocked makes the registry save the progress. p.mu must be held.
func (p *progress) markLocked() {
	p.unsaved = true
	poke(p.saves)
}

// poke puts a value in c when it holds none.
func poke(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

// end forgets the progress when it is that of the task with key. The next save deletes
// what the table holds of it, and its status.
func (p *progress) end(key task.Key) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.task == key {
		p.forgetLocked()
		p.markLocked()
	}
}

// add makes the progress owe the new range r.
func (p *progress) add(r ranger.Range) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.task != (task.Key{}) && r.TimeRange.End.After(p.start) {
		p.added.Add(r.Key)
		p.markLocked()
		poke(p.wake)
	}
}

// change makes the progress owe the values of the range with key.
func (p *progress) change(key ranger.Key) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.task == (task.Key{}) {
		return
	}
	delete(p.refused, key)
	if !p.added.Contains(key) {
		p.changed.Add(key)
	}
	p.markLocked()
	poke(p.wake)
}

// drop forgets the range with key, which a person deleted here. If a pass is sending
// it, one more pass finds it gone.
func (p *progress) drop(key ranger.Key) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.sent.Contains(key) {
		p.sent.Remove(key)
		p.markLocked()
	}
	isSending := p.sending != nil &&
		(p.sending.added.Contains(key) || p.sending.changed.Contains(key))
	if !isSending && !p.added.Contains(key) && !p.changed.Contains(key) {
		return
	}
	p.added.Remove(key)
	p.changed.Remove(key)
	p.doubted.Remove(key)
	delete(p.refused, key)
	if isSending {
		p.changed.Add(key)
		poke(p.wake)
	}
	p.markLocked()
}

// claim makes the task of t that of the progress. The progress starts again from
// nothing when it is that of another task, and when the other Core was rebuilt.
func (p *progress) claim(ctx context.Context, t Target) error {
	p.saveMu.Lock()
	defer p.saveMu.Unlock()
	p.mu.Lock()
	start, walked := p.start, p.walked
	p.mu.Unlock()
	var owed []ranger.Range
	if walked != nil && t.From < start {
		if err := p.cfg.Range.NewRetrieve().Where(ranger.Match(func(
			_ gorp.Context, _ ranger.Retrieve, r *ranger.Range,
		) (bool, error) {
			return r.Origin == nil && r.TimeRange.End.After(t.From) &&
				!r.TimeRange.End.After(start) && !isAfter(r.Key, *walked), nil
		})).Entries(&owed).Exec(ctx, p.cfg.DB); err != nil {
			return err
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	isNew := p.task != t.Task.Key
	if isNew || p.store != t.Identity.StoreKey {
		// The new walk skips a range that ended before the start and is there only as a
		// parent, so a rebuilt Core gets the changes of these ranges from here.
		older := slices.Concat(p.sent.Slice(), p.changed.Slice())
		p.forgetLocked()
		if !isNew {
			p.changed.Add(older...)
		}
	}
	if p.walked != nil {
		for _, r := range owed {
			if !p.sent.Contains(r.Key) {
				p.added.Add(r.Key)
				p.changed.Remove(r.Key)
			}
		}
	}
	clear(p.refused)
	clear(p.doubted)
	p.task, p.link, p.store = t.Task.Key, t.Link, t.Identity.StoreKey
	p.start = t.From
	p.problem = ""
	p.markLocked()
	return nil
}

// isAfter reports whether a comes after b in the order of the walk.
func isAfter(a, b ranger.Key) bool { return gorp.CompareKeys(a, b) > 0 }

// work sends ranges to t until ctx ends.
func (p *progress) work(ctx context.Context, t Target) error {
	brk, err := breaker.NewBreaker(p.cfg.Retry)
	if err != nil {
		return err
	}
	claimed := false
	for {
		if !claimed {
			err = p.claim(ctx, t)
			claimed = err == nil
		}
		more := false
		if claimed {
			more, err = p.step(ctx, t)
		}
		select {
		case <-ctx.Done():
			return nil
		default:
		}
		if errors.Is(err, errMoved) {
			t.OnChange()
			return nil
		}
		p.report(err)
		if err != nil {
			if !brk.Wait(ctx) {
				return nil
			}
			continue
		}
		brk.Reset()
		if more {
			continue
		}
		select {
		case <-ctx.Done():
			return nil
		case <-p.wake:
		}
	}
}

// report shows err in the status. The task shows a link with no connection.
func (p *progress) report(err error) {
	problem := ""
	if err != nil && !link.IsDisconnected(err) {
		problem = err.Error()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.problem != problem {
		p.problem = problem
		p.markLocked()
	}
}

// step sends one batch, or reads the next part of the walk when no range waits. more is
// false when nothing is left.
func (p *progress) step(ctx context.Context, t Target) (more bool, err error) {
	b := p.take()
	if b == nil {
		return p.walk(ctx)
	}
	refused, err := send(ctx, p, t, b)
	p.settle(b, refused, err == nil)
	return err == nil, err
}

// take takes the next ranges to send out of added and changed. It returns nil when none
// wait.
func (p *progress) take() *batch {
	p.mu.Lock()
	defer p.mu.Unlock()
	b := &batch{added: make(set.Set[ranger.Key]), changed: make(set.Set[ranger.Key])}
	move := func(from, to set.Set[ranger.Key]) {
		for key := range from {
			if len(b.added)+len(b.changed) == passSize {
				return
			}
			if _, isRefused := p.refused[key]; !isRefused {
				to.Add(key)
				from.Remove(key)
			}
		}
	}
	move(p.added, b.added)
	move(p.changed, b.changed)
	if len(b.added)+len(b.changed) == 0 {
		return nil
	}
	p.sending = b
	return b
}

// hold makes b owe only the values of ranges, which the other Core has now, those of b
// and their ancestors. When a person deletes one there, the task then never makes it
// again.
func (p *progress) hold(b *batch, ranges ...ranger.Range) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.sending != b {
		return
	}
	for _, r := range ranges {
		if b.added.Contains(r.Key) {
			b.added.Remove(r.Key)
			b.changed.Add(r.Key)
		}
		// The walk still has to send the values of an ancestor that is not in b.
		isAhead := b.changed.Contains(r.Key) &&
			(p.walked == nil || isAfter(r.Key, *p.walked))
		if isAhead || !r.TimeRange.End.After(p.start) {
			p.sent.Add(r.Key)
		}
	}
}

// settle ends the pass that sent b. What it did not send waits again.
func (p *progress) settle(b *batch, refused map[ranger.Key]refusal, sent bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.sending != b {
		return
	}
	p.sending = nil
	for key, why := range refused {
		// A change here during the pass sends the range again.
		if p.doubted.Contains(key) && !p.changed.Contains(key) {
			p.refused[key] = why
		}
		p.doubted.Add(key)
	}
	for key := range b.added {
		if _, isRefused := refused[key]; isRefused || !sent {
			p.added.Add(key)
			p.changed.Remove(key)
		} else {
			p.doubted.Remove(key)
		}
	}
	for key := range b.changed {
		if _, isRefused := refused[key]; isRefused || !sent {
			p.changed.Add(key)
		} else {
			p.doubted.Remove(key)
		}
	}
	p.markLocked()
}

// isUnsent reports whether the task has not sent the parent r yet, and makes r part of
// b then.
func (p *progress) isUnsent(b *batch, r ranger.Range) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, isRefused := p.refused[r.Key]; isRefused || p.sending != b ||
		p.sent.Contains(r.Key) {
		return false
	}
	if !b.added.Contains(r.Key) && !p.added.Contains(r.Key) && p.walked != nil &&
		!isAfter(r.Key, *p.walked) && r.TimeRange.End.After(p.start) {
		return false
	}
	p.added.Remove(r.Key)
	p.changed.Remove(r.Key)
	b.changed.Remove(r.Key)
	b.added.Add(r.Key)
	return true
}

// walk makes the progress owe the next ranges in the order of their keys. more is false
// when the walk has ended.
func (p *progress) walk(ctx context.Context) (more bool, err error) {
	p.mu.Lock()
	walked := p.walked
	p.mu.Unlock()
	if walked != nil && *walked == uuid.Max() {
		return false, nil
	}
	var found []ranger.Range
	q := p.cfg.Range.NewRetrieve().Limit(passSize).Entries(&found)
	if walked != nil {
		q = q.After(*walked)
	}
	if err = q.Exec(ctx, p.cfg.DB); err != nil {
		return false, err
	}
	last := uuid.Max()
	if len(found) == passSize {
		last = found[passSize-1].Key
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.task == (task.Key{}) {
		return false, nil
	}
	for _, r := range found {
		switch {
		case r.Origin != nil || !r.TimeRange.End.After(p.start):
		case p.sent.Contains(r.Key):
			p.sent.Remove(r.Key)
		default:
			p.added.Add(r.Key)
			p.changed.Remove(r.Key)
		}
	}
	p.walked = &last
	p.markLocked()
	return true, nil
}

// save saves the progress when it changed, and deletes it when its task is gone.
func (p *progress) save(ctx context.Context) {
	p.saveMu.Lock()
	defer p.saveMu.Unlock()
	p.mu.Lock()
	if !p.unsaved {
		p.mu.Unlock()
		return
	}
	stored, m, s := p.stored, p.memoryLocked(), p.statusLocked()
	p.unsaved = false
	p.mu.Unlock()
	// The lists have no bound, so no commit waits for the sorts. Their order means
	// nothing.
	for _, keys := range [][]ranger.Key{
		m.Sent, m.Added, m.Changed,
	} {
		slices.SortFunc(keys, func(a, b ranger.Key) int {
			return bytes.Compare(a[:], b[:])
		})
	}
	keep := false
	if err := p.cfg.DB.WithTx(ctx, func(tx gorp.Tx) (err error) {
		if keep, err = p.write(ctx, tx, m, s); err != nil || keep || !stored {
			return err
		}
		if err = p.memories.NewDelete().
			Where(gorp.MatchKeys[uuid.UUID, *Memory](p.there)).
			Exec(ctx, tx); err != nil {
			return err
		}
		return p.cfg.Status.NewWriter(tx).Delete(ctx, s.Key)
	}); err != nil {
		p.cfg.L.Error(
			"failed to save the progress of the ranges of a copy",
			zap.String("key", s.Key),
			zap.Error(err),
		)
		p.mu.Lock()
		p.markLocked()
		p.mu.Unlock()
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stored = keep
	if !keep && p.task == m.Task {
		p.forgetLocked()
	}
}

// write stores m, and s with the names of its task and of the other Core. It stores
// nothing and returns false when the task is gone.
func (p *progress) write(
	ctx context.Context,
	tx gorp.Tx,
	m Memory,
	s status.Status[any],
) (bool, error) {
	if m.Task == (task.Key{}) {
		return false, nil
	}
	var t task.Task
	if err := p.cfg.Task.NewRetrieve().
		Where(task.MatchKeys(m.Task)).
		Entry(&t).
		Exec(ctx, tx); err != nil {
		return false, errors.Skip(err, query.ErrNotFound)
	}
	if err := p.memories.NewCreate().Entry(&m).Exec(ctx, tx); err != nil {
		return false, err
	}
	var l link.Link
	if err := p.cfg.Link.NewRetrieve().
		Where(link.MatchKeys(m.Link)).
		Entry(&l).
		Exec(ctx, tx); err != nil {
		if errors.Is(err, query.ErrNotFound) {
			// Without its link, the copy waits for the next start of the task.
			return true, nil
		}
		return false, err
	}
	s.Name, s.Message = t.Name, Message(l.Name)
	if err := p.cfg.Status.NewWriter(tx).Set(ctx, &s); err != nil {
		return false, err
	}
	return true, nil
}

const messagePrefix = "Progress of the ranges to "

// memoryLocked returns what a save stores, with its keys in no order. p.mu must be
// held.
func (p *progress) memoryLocked() Memory {
	added, changed := p.owedLocked()
	return Memory{
		Core:    p.there,
		Task:    p.task,
		Link:    p.link,
		Store:   p.store,
		Start:   p.start,
		Walked:  p.walked,
		Sent:    p.sent.Slice(),
		Added:   added.Slice(),
		Changed: changed.Slice(),
	}
}

// owedLocked returns the ranges that wait or are on their way. p.mu must be held.
func (p *progress) owedLocked() (added, changed set.Set[ranger.Key]) {
	added, changed = p.added.Copy(), p.changed.Copy()
	if p.sending != nil {
		maps.Copy(added, p.sending.added)
		maps.Copy(changed, p.sending.changed)
	}
	for key := range added {
		changed.Remove(key)
	}
	return added, changed
}

// statusLocked returns the status that tells a person how far the ranges are, without
// the names of the task and of the other Core. p.mu must be held.
func (p *progress) statusLocked() status.Status[any] {
	added, changed := p.owedLocked()
	s := status.Status[any]{
		Key:         statusKey(p.there),
		Variant:     status.VariantInfo,
		Description: p.describeLocked(len(added), len(changed)),
		Time:        telem.Now(),
	}
	if p.problem != "" || len(p.refused) > 0 {
		s.Variant = status.VariantWarning
	}
	return s
}

// describeLocked says what the other Core still misses. p.mu must be held.
func (p *progress) describeLocked(added, changed int) string {
	var text []string
	if p.problem != "" {
		text = append(text, "The last try failed, and the task tries again by itself: "+
			strings.TrimSuffix(p.problem, ".")+".")
	}
	refused := slices.SortedFunc(maps.Values(p.refused), func(a, b refusal) int {
		return cmp.Or(cmp.Compare(a.name, b.name), cmp.Compare(a.reason, b.reason))
	})
	for i, r := range refused {
		if i == namedRefusals {
			text = append(text, fmt.Sprintf(
				"It also refused %s.", count(len(refused)-i, "range"),
			))
			break
		}
		text = append(text, fmt.Sprintf(
			"The other Core refused %s: %s.", r.name, strings.TrimSuffix(r.reason, "."),
		))
	}
	if len(refused) > 0 {
		text = append(text, "Change a refused range, or start the task again, to send "+
			"it again.")
	}
	if p.walked == nil || *p.walked != uuid.Max() {
		text = append(text, "Not all older ranges are looked at yet.")
	}
	if waiting := added + changed - len(refused); waiting > 0 {
		text = append(text, count(waiting, "range")+" to send.")
	}
	if len(text) == 0 {
		return "The other Core has every range."
	}
	return strings.Join(text, " ")
}

// count returns n with noun, such as "1 range" or "2 ranges".
func count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
