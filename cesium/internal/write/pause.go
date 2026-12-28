// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package write

import (
	"context"
	"slices"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

const (
	// pausesToMove is the count of pauses at which a key moves to a clock of its own.
	pausesToMove = 64
	// pausesToFollow is the count of pauses at which a key joins the move of a key
	// whose last sample ends where its own does.
	pausesToFollow = 48
)

// adaptive is the state of a group whose frames can hold some of its keys.
type adaptive struct {
	// declared is the clock of the group that the open declared, or zero for that group
	// itself.
	declared channel.Key
	// moves is false for a group that moves no key: one of a bounded or an unstored
	// writer.
	moves bool
	// holder names the writer in the claims of a group that a move makes.
	holder any
	// pauses holds the pause count of each key of the group.
	pauses map[channel.Key]*pauses
	// cut is true when the running write skipped each key of the group with samples in
	// its frame.
	cut bool
}

// pauses is the pause count of one key in its open segment. A key pauses at a frame
// that holds it when its last sample does not end at the next alignment of its group,
// in the same stretch. A key starts a new pointer in each stretch, paused or not.
type pauses struct {
	n int
	// segment is the open segment whose pauses n counts, or zero for none.
	segment uint64
	// end is the alignment after the last sample of the key, or zero before its first.
	end telem.Alignment
	// pausedAt is the Write of the writer at which the key paused, or zero for none.
	// The pause counts once that Write lands.
	pausedAt int
}

// count returns the pauses of the key once write, the current Write, lands.
func (p *pauses) count(write int) int {
	if p.pausedAt == write {
		return p.n + 1
	}
	return p.n
}

func newAdaptive(declared channel.Key, moves bool, holder any) *adaptive {
	return &adaptive{
		declared: declared,
		moves:    moves,
		holder:   holder,
		pauses:   make(map[channel.Key]*pauses),
	}
}

// load starts the pause count of each of keys at the pauses in the open segment that
// w holds for it.
func (a *adaptive) load(w *groupWriter, keys []*groupKey) error {
	for _, lk := range keys {
		p := &pauses{}
		a.pauses[lk.ch.Key] = p
		if w.unstored {
			continue
		}
		seg, held, err := w.st.Held(lk.ch.Key)
		if err != nil {
			return err
		}
		if held {
			p.segment = seg.ID
		}
		if last, ok := seg.Pointers.Last(); held && ok {
			p.n, p.end = pausesIn(seg.Pointers), last.Alignment.AddSamples(last.Samples)
		}
	}
	return nil
}

// recount starts the count of lk again when lk has no open segment, as the checked
// frame then starts one, or when lk has another open segment than the one that p
// counts, such as one that it took over. It then counts the pauses in that segment.
func (a *adaptive) recount(w *groupWriter, lk *groupKey, p *pauses) error {
	if lk.w == nil {
		p.n, p.segment = 0, 0
		return nil
	}
	if lk.id == p.segment {
		return nil
	}
	p.n, p.segment = 0, lk.id
	seg, held, err := w.st.Held(lk.ch.Key)
	if err != nil {
		return err
	}
	if held && seg.ID == lk.id {
		p.n = pausesIn(seg.Pointers)
	}
	return nil
}

// pausesIn returns the number of pauses that pointers, those of one segment, hold: each
// gap between two pointers of one domain. A key that goes on in a new domain starts a
// pointer with no pause.
func pausesIn(pointers state.Pointers) int {
	var (
		n   int
		end telem.Alignment
	)
	for i, p := range pointers.All() {
		if i > 0 && p.Alignment.DomainIndex() == end.DomainIndex() &&
			p.Alignment != end {
			n++
		}
		end = p.Alignment.AddSamples(p.Samples)
	}
	return n
}

// present applies the presence rule of an adaptive group w to a frame that holds count
// series of w, of n samples each: a frame with a series of a key needs the stamps, and
// one with only the stamps stores nothing.
func (a *adaptive) present(
	w *groupWriter,
	clock telem.Series,
	n int64,
	count int,
) (telem.Series, int64, error) {
	if w.byKey[w.clock].frame != w.frames {
		data := make([]channel.Key, 0, count)
		for _, lk := range w.keys {
			if lk.ch.Key != w.clock && lk.frame == w.frames {
				data = append(data, lk.ch.Key)
			}
		}
		return clock, 0, missingChannelError(w.named(), w.named(), data)
	}
	if count == 1 {
		return clock, 0, nil
	}
	return clock, n, nil
}

// moved returns true for a group that a pause move made.
func (w *groupWriter) moved() bool { return w.adapt != nil && w.adapt.declared != 0 }

// lands returns true when the checked frame holds a series of lk that w writes.
func (w *groupWriter) lands(lk *groupKey) bool {
	return lk.frame == w.frames && !w.skips.holds(w, lk.ch.Key)
}

// adaptFrame asks skip once for each series of fr of a key of an adaptive group, and
// leaves out each one that skip skips. It then adds the stamps of each group that a
// move made, when fr holds one of its keys. It returns true when it left out a series.
func (w *Writer) adaptFrame(fr channel.Frame) (channel.Frame, bool) {
	adapts := false
	for _, g := range w.groups {
		if g.adapt == nil {
			continue
		}
		g.adapt.cut = false
		adapts = true
	}
	if !adapts {
		return fr, false
	}
	w.excluded = w.excluded[:0]
	for _, g := range w.groups {
		if g.adapt == nil || w.skips.ask == nil {
			continue
		}
		lost, kept := false, false
		for i, k := range fr.RawKeys() {
			_, ok := g.byKey[k]
			if !ok || k == g.clock || fr.ShouldExcludeRaw(i) {
				continue
			}
			if !w.skips.asked(g, k) {
				kept = true
				continue
			}
			w.excluded = append(w.excluded, k)
			lost = lost || fr.RawSeriesAt(i).Len() > 0
		}
		g.adapt.cut = lost && !kept
	}
	cut := len(w.excluded) > 0
	return withStamps(fr.ExcludeKeys(w.excluded), w.groups), cut
}

// withStamps returns a copy of fr that adds, for each of groups that a move made, the
// stamps of its declared group under its clock, when fr holds a series of a key of it.
// It returns fr when it adds no stamps. The copy keeps the arrays of the caller's frame
// as they were.
func withStamps(fr channel.Frame, groups []*groupWriter) channel.Frame {
	n := 0
	for _, g := range groups {
		if _, ok := declaredStamps(fr, g); ok {
			n++
		}
	}
	if n == 0 {
		return fr
	}
	keys := make([]channel.Key, 0, fr.Count()+n)
	series := make([]telem.Series, 0, fr.Count()+n)
	for i, k := range fr.RawKeys() {
		if !fr.ShouldExcludeRaw(i) {
			keys, series = append(keys, k), append(series, fr.RawSeriesAt(i))
		}
	}
	for _, g := range groups {
		if s, ok := declaredStamps(fr, g); ok {
			keys, series = append(keys, g.clock), append(series, s)
		}
	}
	return telem.MultiFrame(keys, series)
}

// declaredStamps returns the stamps of the declared group of g, a group that a move
// made, when fr holds a series of a key of g and none of its clock.
func declaredStamps(fr channel.Frame, g *groupWriter) (telem.Series, bool) {
	if !g.moved() {
		return telem.Series{}, false
	}
	var (
		stamps       telem.Series
		found, holds bool
	)
	for i, k := range fr.RawKeys() {
		if fr.ShouldExcludeRaw(i) {
			continue
		}
		switch _, ok := g.byKey[k]; {
		case k == g.clock:
			return telem.Series{}, false
		case k == g.adapt.declared:
			stamps, found = fr.RawSeriesAt(i), true
		case ok:
			holds = true
		}
	}
	return stamps, found && holds
}

// movePauses counts the pauses of the keys of each adaptive group in fr, the checked
// frame, and moves each set of ready keys to a clock of its own. It returns fr with the
// stamps of each new group, and true when a key moved.
func (w *Writer) movePauses(
	ctx context.Context,
	fr channel.Frame,
) (channel.Frame, bool, error) {
	moved := false
	for i := 0; i < len(w.groups); i++ {
		g := w.groups[i]
		if g.adapt == nil {
			continue
		}
		sets, err := g.countPauses(w.writes)
		if err != nil {
			return fr, moved, w.fail(err)
		}
		if len(sets) == 0 {
			continue
		}
		opens, errs := w.openPauses(ctx, g, sets)
		for j, keys := range sets {
			var p *groupWriter
			p, err = w.movePause(ctx, g, keys, opens[j].w, errs[j])
			if p != nil {
				// Close releases the open segments that g left before the claims of p,
				// and Sync syncs p after g. A Sync that waits with the lock released
				// still ranges over the groups it started with, so the insert never
				// shifts them in place.
				w.groups = slices.Insert(slices.Clip(w.groups), i+1, p)
				i++
				fr, moved = withStamps(fr, w.groups[i:i+1]), true
			}
			if err != nil {
				for _, o := range opens[j+1 : len(sets)] {
					if o.w.st != nil {
						err = errors.Join(
							err,
							o.w.close(context.WithoutCancel(ctx)),
						)
					}
				}
				return fr, moved, err
			}
		}
	}
	return fr, moved, nil
}

// countPauses marks a pause of each key of the checked frame that pauses in its open
// segment, which counts once the frame lands, and returns the sets of keys that move. A
// key is ready from its 64th pause on, at a frame that holds it once w committed each
// of its samples. The ready keys whose last samples end at one alignment move together,
// with each committed key of the frame that ends there and has at least 48 pauses. No
// key moves when every key of w would.
func (w *groupWriter) countPauses(write int) ([][]*groupKey, error) {
	a := w.adapt
	if w.in.n == 0 || w.in.held {
		return nil, nil
	}
	next := telem.NewAlignment(w.number, w.next)
	var ready []*groupKey
	for _, lk := range w.keys {
		if lk.ch.Key == w.clock || !w.lands(lk) {
			continue
		}
		p := a.pauses[lk.ch.Key]
		if err := a.recount(w, lk, p); err != nil {
			return nil, err
		}
		if lk.w != nil && w.number != 0 && p.end.DomainIndex() == w.number &&
			p.end != next {
			p.pausedAt = write
		}
		if a.moves && p.count(write) >= pausesToMove && len(lk.ranges) == 0 {
			ready = append(ready, lk)
		}
	}
	var (
		sets   [][]*groupKey
		ends   []telem.Alignment
		moving int
	)
	for _, r := range ready {
		end := a.pauses[r.ch.Key].end
		if slices.Contains(ends, end) {
			continue
		}
		ends = append(ends, end)
		var set []*groupKey
		for _, lk := range w.keys {
			p, ok := a.pauses[lk.ch.Key]
			if ok && p.end == end && p.count(write) >= pausesToFollow &&
				len(lk.ranges) == 0 &&
				w.lands(lk) {
				set = append(set, lk)
			}
		}
		sets, moving = append(sets, set), moving+len(set)
	}
	if moving == len(w.keys)-1 {
		return nil, nil
	}
	return sets, nil
}

// movePause moves keys of src to p, the group that openPauses opened for them with the
// error err, and returns p. When the move fails before the claims of keys move, the
// keys stay, their counts start again, and the error goes to the error handler. It then
// returns nil, with an error only when ctx ended.
func (w *Writer) movePause(
	ctx context.Context,
	src *groupWriter,
	keys []*groupKey,
	p *groupWriter,
	err error,
) (*groupWriter, error) {
	if err == nil {
		moving := make([]channel.Key, len(keys))
		for i, lk := range keys {
			moving[i] = lk.ch.Key
		}
		var ok bool
		if ok, err = src.st.MoveTo(ctx, p.st, moving); err == nil && ok {
			return p, w.fail(src.leave(p, keys))
		}
	}
	if p.st != nil {
		err = errors.Join(err, p.close(context.WithoutCancel(ctx)))
	}
	if ctx.Err() != nil {
		return nil, errors.Join(err, ctx.Err())
	}
	if err != nil {
		src.e.ErrorHandler(errors.Wrap(err, "pause move failed"))
	}
	for _, lk := range keys {
		p := src.adapt.pauses[lk.ch.Key]
		p.n, p.pausedAt = 0, 0
	}
	return nil, nil
}

// openPauses opens a group for each of sets, keys of src that move, as an open of the
// groups does: on the clock that the keys continue, or else on a new clock key with its
// directory and the files of the keys. It opens the state writer of each group as an
// inheriting open from the first stamp of the checked frame, so src still claims the
// keys. It returns the groups, the first of which hold sets in order, and the error of
// each. A group has a state writer when its open got that far.
func (w *Writer) openPauses(
	ctx context.Context,
	src *groupWriter,
	sets [][]*groupKey,
) ([]opening, []error) {
	opens := make([]opening, len(sets), len(sets)+len(w.groups))
	for i, keys := range sets {
		opens[i] = src.pauseGroup(keys)
	}
	// No move continues a clock of this writer.
	for _, g := range w.groups {
		opens = append(opens, opening{cfg: state.WriterConfig{Clock: g.clock}})
	}
	errs := make([]error, len(sets))
	if err := w.writers.pickClocks(ctx, opens); err != nil {
		for i := range errs {
			errs[i] = err
		}
		return opens, errs
	}
	for i := range sets {
		errs[i] = w.openPause(ctx, src, opens, i)
	}
	return opens, errs
}

// pauseGroup returns the group that a move of keys of w makes, with no clock.
func (w *groupWriter) pauseGroup(keys []*groupKey) opening {
	first := w.in.first
	p := &groupWriter{
		e:          w.e,
		history:    w.history,
		byKey:      make(map[channel.Key]*groupKey, len(keys)+1),
		lastCommit: first,
		start:      first,
		fresh:      true,
		started:    w.started,
		syncClock:  w.syncClock,
		lock:       w.lock,
		skips:      w.skips,
		due:        w.due,
		skipsLate:  w.skipsLate,
	}
	cfg := state.WriterConfig{
		Keys:       make([]state.WriterKey, 0, len(keys)+1),
		Start:      first,
		Inheriting: true,
		Drops:      w.e.State.Drops(),
		Holder:     w.adapt.holder,
	}
	for _, lk := range keys {
		moved := &groupKey{ch: lk.ch, code: lk.code}
		p.byKey[lk.ch.Key] = moved
		p.keys = append(p.keys, moved)
		cfg.Keys = append(cfg.Keys, state.WriterKey{
			Key:      lk.ch.Key,
			DataType: uint8(lk.code),
		})
	}
	return opening{w: p, cfg: cfg}
}

// openPause opens the state writer of opens[i], a group of a move of keys of src, as
// openGroup does. On a new clock, it then makes the directory and the files of the
// group.
func (w *Writer) openPause(
	ctx context.Context,
	src *groupWriter,
	opens []opening,
	i int,
) error {
	if err := w.writers.openGroup(ctx, opens, i); err != nil {
		return err
	}
	p := opens[i].w
	p.adapt = newAdaptive(src.named(), true, src.adapt.holder)
	if opens[i].cfg.Continuing {
		return nil
	}
	// The log names no file of a move that fails here.
	for _, lk := range p.keys {
		if err := p.append(ctx, lk, nil); err != nil {
			return err
		}
	}
	return nil
}

// leave takes keys, whose claims moved to p, out of the keys of w. w keeps each in
// extra with the open segment that it left. p then takes over the open segment of each
// key that the state gave it, and starts the pause count of each key.
func (w *groupWriter) leave(p *groupWriter, keys []*groupKey) error {
	for _, lk := range keys {
		k := lk.ch.Key
		w.st.Forget(k)
		delete(w.byKey, k)
		delete(w.adapt.pauses, k)
		w.keys = slices.DeleteFunc(w.keys, func(o *groupKey) bool { return o == lk })
		w.extra = append(w.extra, lk)
	}
	var taken []*groupKey
	for _, lk := range p.keys {
		if lk.ch.Key != p.clock && lk.w == nil {
			taken = append(taken, lk)
		}
	}
	if err := p.takeOver(taken, p.start); err != nil {
		return err
	}
	return p.adapt.load(p, p.keys[1:])
}

// wrote leaves out of fr, a written frame, the stamps of each adaptive group that
// stored no sample of it, names the clock of each adaptive group in its series, and
// keeps the end of the last sample and the pause count of each key that a group wrote.
func (w *Writer) wrote(fr channel.Frame) channel.Frame {
	w.excluded = w.excluded[:0]
	adapts := false
	for _, g := range w.groups {
		a := g.adapt
		if a == nil {
			continue
		}
		adapts = true
		if g.in.n == 0 && !g.in.held {
			w.excluded = append(w.excluded, g.clock)
		}
		if !g.landed {
			continue
		}
		end := telem.NewAlignment(g.number, g.next)
		for _, lk := range g.keys {
			if lk.ch.Key != g.clock && g.lands(lk) {
				p := a.pauses[lk.ch.Key]
				if lk.id != p.segment {
					p.n, p.segment = 0, lk.id
				} else if p.pausedAt == w.writes {
					p.n++
				}
				p.end = end
			}
		}
	}
	if !adapts {
		return fr
	}
	fr = fr.ExcludeKeys(w.excluded)
	for i, k := range fr.RawKeys() {
		if fr.ShouldExcludeRaw(i) {
			continue
		}
		for _, g := range w.groups {
			if _, ok := g.byKey[k]; ok && g.adapt != nil {
				s := fr.RawSeriesAt(i)
				s.Clock = g.clock
				fr.SetRawSeriesAt(i, s)
				break
			}
		}
	}
	return fr
}

// adapt makes each adaptive group of cfg adaptive, and starts the pause count of each
// of its keys. It closes the groups when that fails.
func (w *Writer) adapt(ctx context.Context, cfg WriterConfig) error {
	moves := !cfg.Bounded && !cfg.Unstored
	for i, g := range cfg.Groups {
		if !g.Adaptive {
			continue
		}
		lw := w.groups[i]
		lw.adapt = newAdaptive(0, moves, cfg.Holder)
		w.skips.answered = make(set.Set[channel.Key])
		w.skips.skipped = make(set.Set[channel.Key])
		if err := lw.adapt.load(lw, lw.keys[1:]); err != nil {
			for _, opened := range w.groups {
				err = errors.Join(err, opened.close(context.WithoutCancel(ctx)))
			}
			return err
		}
	}
	return nil
}
