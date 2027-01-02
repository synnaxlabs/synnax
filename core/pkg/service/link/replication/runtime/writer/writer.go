// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package writer writes the samples of channels to their copies on another Core.
package writer

import (
	"cmp"
	"context"
	"io"
	"maps"
	"slices"
	"sort"

	"github.com/samber/lo"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/framer/late"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/reduce"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/slot"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/unsafe"
)

// maxOpen is the most requests of a Writer that wait for an answer, and the room for
// their answers. The other Core stops to read when its answers find no room, and a
// Write that waits for it takes none.
const maxOpen = 1024

// errClosed is why a Writer ended when the other Core gave no reason.
var errClosed = errors.New("the other Core closed the writer")

// Copy is the channel on another Core that gets the samples of a channel here.
type Copy struct {
	// Key is its key on the other Core.
	Key channel.Key
	// DataType is the data type of the samples of the channel here.
	DataType telem.DataType
	// Unit is the key of the unit of the samples of the channel here, or
	// telem.UnknownUnit.
	Unit uint16
	// LostUnit gives the samples here with the key channel.UnlabeledUnit the unknown
	// unit on the other Core, where that key can have a unit that is not theirs. Unit
	// must then be telem.UnknownUnit.
	LostUnit bool
	// Slot makes the Writer send only the first sample of each slot. Zero stands for
	// every sample.
	Slot slot.Slot
	// Served is the time before which the Writer sends no sample of a copy with a Slot,
	// such as the end of a slot of which the copy has its sample.
	Served telem.TimeStamp
}

// Config is the configuration of a Writer.
type Config struct {
	// Stream opens the stream of the Writer.
	//
	// [REQUIRED]
	Stream streamFunc
	// Copies holds the copy of each channel here.
	//
	// [REQUIRED]
	Copies map[channel.Key]Copy
	// Groups holds each channel here once, with those that share its clock.
	//
	// [REQUIRED]
	Groups []channel.Keys
	// GiveUnits gives the copy of each channel here the unit with the key that it gets,
	// as far as the copy lacks it. The Writer calls it each time before it opens a
	// writer on the other Core, which refuses a unit that a copy lacks. GiveUnits must
	// not keep the map.
	//
	// [REQUIRED]
	GiveUnits func(context.Context, map[channel.Key]uint16) error
	// Name is the name that the other Core shows for the writer.
	//
	// [REQUIRED]
	Name string
	// Mode is whether the other Core also streams the samples.
	//
	// [REQUIRED]
	Mode framer.WriterMode
	// OnSkip gets the spans that can hold samples that the Writer left out: the time
	// before a sample that does not follow the last one here, and the samples that are
	// older than one that the Writer has handled.
	//
	// [REQUIRED]
	OnSkip func([]late.Fill)
	// OnStore gets the span of each channel that the other Core stores.
	//
	// [REQUIRED]
	OnStore func([]late.Fill)
	// OnRefuse gets the answer and the span of each channel when the other Core did not
	// store samples or did not end a domain.
	//
	// [REQUIRED]
	OnRefuse func(Response, []late.Fill)
	// OnHold gets channels here and the time for which the Writer keeps other writers
	// off their copies, once it opens and after each change.
	//
	// [REQUIRED]
	OnHold func(channel.Keys, Hold)
}

// Hold is the time for which a Writer keeps other writers off a copy. The end of a
// domain frees no time until the next domain begins.
type Hold struct {
	// From is the time from which on the Writer keeps other writers off, or
	// telem.TimeStampMax before its first write.
	From telem.TimeStamp
	// Next is what From becomes once the other Core answered each commit.
	Next telem.TimeStamp
}

// Writer writes samples of this Core to their copies on another Core. A domain there
// ends wherever one ends here, and wherever the Writer left samples out: a gap inside a
// domain there can never be filled. A Writer is not safe for concurrent use.
type Writer struct {
	cfg Config
	// errors decodes the errors of the other Core.
	errors *errors.Codec
	// from holds, for each channel here, the time before which the Writer wrote every
	// sample or gave its span to OnSkip.
	from map[channel.Key]telem.TimeStamp
	// next holds, for each clock here, the alignment that goes on with what the Writer
	// wrote.
	next map[uint32]telem.Alignment
	// types and units hold what the open writer stores for each channel here.
	types map[channel.Key]telem.DataType
	units map[channel.Key]uint16
	// served holds Copy.Served of each channel as of when the open writer opened.
	served map[channel.Key]telem.TimeStamp
	groups []group
	stream freighter.ClientStream[Request, Response]
	// answers closes after the last answer. failed then holds what ended the stream.
	answers chan Response
	failed  error
	// written holds the span of each channel that no commit covers.
	written map[channel.Key]telem.TimeRange
	// commits holds each commit, and endings the clocks of each end of a domain, that
	// the other Core has not answered, oldest first.
	commits []commit
	endings []channel.Keys
}

// commit is a commit on the other Core.
type commit struct {
	// spans holds the span of each channel here that it stores.
	spans map[channel.Key]telem.TimeRange
	// begins holds, by clock, the start of each domain that begins in it.
	begins map[channel.Key]telem.TimeStamp
}

// group is a set of channels here whose copies share a clock, so they also share Slot.
type group struct {
	keys channel.Keys
	slot slot.Slot
	// served is Copy.Served of the channels as of now.
	served telem.TimeStamp
	// clock is the clock of the copies.
	clock channel.Key
	// ends is true when the domain of the copies ends before the next write.
	ends bool
	// hold is what OnHold got last.
	hold Hold
	// begins is the start of a domain that no commit holds yet, or zero.
	begins telem.TimeStamp
}

// Open opens a Writer that has handled every sample before the time of its channel in
// from, which must hold each channel. ctx ends the Writer.
func Open(
	ctx context.Context,
	cfg Config,
	from map[channel.Key]telem.TimeStamp,
) (*Writer, error) {
	w := &Writer{
		cfg:     cfg,
		errors:  link.NewErrorCodec(),
		from:    maps.Clone(from),
		next:    make(map[uint32]telem.Alignment),
		types:   make(map[channel.Key]telem.DataType, len(cfg.Copies)),
		units:   make(map[channel.Key]uint16, len(cfg.Copies)),
		served:  make(map[channel.Key]telem.TimeStamp, len(cfg.Copies)),
		written: make(map[channel.Key]telem.TimeRange),
	}
	for key, c := range cfg.Copies {
		w.types[key], w.units[key], w.served[key] = c.DataType, c.Unit, c.Served
	}
	if err := w.reopen(ctx, w.splitBySlot(cfg.Groups)); err != nil {
		return nil, err
	}
	return w, nil
}

// splitBySlot splits each of groups into those whose copies keep the same samples.
func (w *Writer) splitBySlot(groups []channel.Keys) []channel.Keys {
	split := make([]channel.Keys, 0, len(groups))
	for _, keys := range groups {
		split = append(split, lo.PartitionBy(keys, func(key channel.Key) slot.Slot {
			return w.cfg.Copies[key].Slot
		})...)
	}
	return split
}

// reopen opens the writer on the other Core with a time group for each of groups.
func (w *Writer) reopen(ctx context.Context, groups []channel.Keys) error {
	cfg := config{
		ControlSubject: control.WriterSubject{Name: w.cfg.Name},
		TimeGroups:     make([]channel.Keys, len(groups)),
		DataTypes:      make(map[channel.Key]telem.DataType, len(w.cfg.Copies)),
		UnitKeys:       make(map[channel.Key]uint16, len(w.cfg.Copies)),
		Mode:           w.cfg.Mode,
	}
	var types []telem.DataType
	for i, keys := range groups {
		for _, key := range keys {
			copied := w.cfg.Copies[key].Key
			cfg.TimeGroups[i] = append(cfg.TimeGroups[i], copied)
			cfg.DataTypes[copied], cfg.UnitKeys[copied] = w.types[key], w.units[key]
			types = append(types, w.types[key])
		}
		cfg.Keys = append(cfg.Keys, cfg.TimeGroups[i]...)
	}
	if err := w.cfg.GiveUnits(ctx, w.units); err != nil {
		return err
	}
	stream, err := w.cfg.Stream(ctx, path, newCodec(cfg.Keys, types))
	if err != nil {
		return err
	}
	if err = stream.Send(Request{
		Command: framer.WriterCommandOpen, Config: cfg,
	}); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	opened, err := w.receive(stream)
	if err != nil {
		return err
	}
	if len(opened.Clocks) != len(groups) {
		return errors.Newf(
			"the other Core opened %d clocks for %d time groups",
			len(opened.Clocks), len(groups),
		)
	}
	for _, g := range w.groups {
		for _, key := range g.keys {
			w.served[key] = g.served
		}
	}
	// A writer with no start begins a domain with its first write.
	w.groups = make([]group, len(groups))
	for i, keys := range groups {
		w.groups[i] = group{
			keys: keys, clock: opened.Clocks[i], slot: w.cfg.Copies[keys[0]].Slot,
			// A channel that is not as far as the others must lose no sample.
			served: lo.Min(lo.Map(keys, func(
				key channel.Key, _ int,
			) telem.TimeStamp {
				return w.served[key]
			})),
			hold: Hold{From: telem.TimeStampMax, Next: telem.TimeStampMax},
		}
		w.cfg.OnHold(keys, w.groups[i].hold)
	}
	w.stream, w.answers, w.failed = stream, make(chan Response, maxOpen), nil
	go w.listen(stream, w.answers)
	return nil
}

func (w *Writer) receive(
	stream freighter.ClientStream[Request, Response],
) (Response, error) {
	res, err := stream.Receive()
	if err == nil {
		err = w.errors.Decode(res.Err)
	}
	return res, err
}

// piece holds the series of a frame that share a clock and their alignments.
type piece struct {
	clock  uint32
	bounds telem.AlignmentBounds
	stamps telem.Series
	series map[channel.Key]telem.Series
}

// pieces returns the pieces of fr in the order of their alignments. It returns an error
// when fr does not hold the stamps of a series.
func (w *Writer) pieces(fr framer.Frame) ([]*piece, error) {
	type place struct {
		clock  uint32
		bounds telem.AlignmentBounds
	}
	var (
		pieces []*piece
		placed = make(map[place]*piece)
		stamps = make(map[uint32]telem.MultiSeries)
	)
	for key, s := range fr.Entries() {
		c, copied := w.cfg.Copies[key]
		if !copied || s.Len() == 0 {
			continue
		}
		if c.LostUnit && s.Unit == uint16(channel.UnlabeledUnit) {
			s.Unit = telem.UnknownUnit
		}
		at := place{clock: s.Clock, bounds: s.AlignmentBounds()}
		p, ok := placed[at]
		if !ok {
			if _, read := stamps[s.Clock]; !read {
				stamps[s.Clock] = fr.Get(channel.Key(s.Clock))
			}
			own, held := stamps[s.Clock].Within(at.bounds)
			if !held {
				return nil, reduce.ErrNoTimes
			}
			p = &piece{
				clock:  s.Clock,
				bounds: at.bounds,
				stamps: own,
				series: make(map[channel.Key]telem.Series),
			}
			placed[at], pieces = p, append(pieces, p)
		}
		p.series[key] = s
	}
	slices.SortStableFunc(pieces, func(a, b *piece) int {
		return cmp.Compare(a.timeRange().Start, b.timeRange().Start)
	})
	return pieces, nil
}

func (p *piece) timeRange() telem.TimeRange {
	return telem.TimeRange{
		Start: p.stamps.ValueAt[telem.TimeStamp](0),
		End:   p.stamps.ValueAt[telem.TimeStamp](int(p.stamps.Len())-1) + 1,
	}
}

// Write writes the samples of fr.
func (w *Writer) Write(ctx context.Context, fr framer.Frame) error {
	pieces, err := w.pieces(fr)
	if err != nil {
		return err
	}
	for i, p := range pieces {
		var skipped []late.Fill
		tr := p.timeRange()
		older := lo.SomeBy(lo.Keys(p.series), func(key channel.Key) bool {
			return tr.Start < w.from[key]
		})
		if older {
			// Some of the channels can have handled less than the others, so each one
			// goes on after p. A later gap would give its samples a second time.
			for key := range p.series {
				skipped = append(skipped, late.Fill{
					Channel: key,
					TimeRange: telem.TimeRange{
						Start: min(tr.Start, w.from[key]), End: tr.End,
					},
				})
				w.from[key] = max(w.from[key], tr.End)
			}
			w.cfg.OnSkip(skipped)
			continue
		}
		// The positions must not pass p when this fails.
		if err = w.fit(ctx, pieces[i:]); err != nil {
			return err
		}
		breaks := w.next[p.clock] != p.bounds.Lower
		w.next[p.clock] = p.bounds.Upper
		for key := range p.series {
			if gap := w.from[key].Range(tr.Start); breaks && gap.Start < gap.End {
				skipped = append(skipped, late.Fill{Channel: key, TimeRange: gap})
			}
			w.from[key] = tr.End
		}
		if len(skipped) > 0 {
			w.cfg.OnSkip(skipped)
		}
		if err = w.writePiece(p, breaks); err != nil {
			return err
		}
	}
	return nil
}

// Break makes the next samples of each clock begin a domain there, also when they go on
// with the last ones. The copies can then hold samples between the two.
func (w *Writer) Break() { clear(w.next) }

// writePiece writes p, which fits. When breaks is true, it ends the domains of the
// copies first.
func (w *Writer) writePiece(p *piece, breaks bool) error {
	var (
		tr   = p.timeRange()
		ends channel.Keys
		fr   framer.Frame
	)
	for i := range w.groups {
		g := &w.groups[i]
		if _, held := p.series[g.keys[0]]; !held {
			continue
		}
		g.ends = g.ends || breaks
		kept := g.keep(p.stamps)
		if kept.len() == 0 {
			continue
		}
		stamps := kept.of(p.stamps)
		start, hold := stamps.ValueAt[telem.TimeStamp](0), g.hold
		if g.ends || hold.From == telem.TimeStampMax {
			hold.Next = start
		}
		if g.ends {
			ends = append(ends, g.clock)
			g.ends, g.begins = false, start
		}
		hold.From = min(hold.From, start)
		w.hold(g, hold)
		// The clock of the samples here means nothing on the other Core.
		stamps.Clock = uint32(g.clock)
		fr = fr.Append(g.clock, stamps)
		for _, key := range g.keys {
			samples := kept.of(p.series[key])
			samples.Clock = uint32(g.clock)
			fr = fr.Append(w.cfg.Copies[key].Key, samples)
		}
	}
	for key := range p.series {
		span, ok := w.written[key]
		if !ok {
			span = tr
		}
		w.written[key] = span.Union(tr)
	}
	if fr.Empty() {
		return nil
	}
	if len(ends) > 0 {
		if err := w.makeRoom(); err != nil {
			return err
		}
		w.endings = append(w.endings, ends)
		if err := w.stream.Send(Request{
			Command: framer.WriterCommandEndDomain,
			Config:  config{Keys: ends},
		}); err != nil {
			return err
		}
	}
	return w.stream.Send(Request{Command: framer.WriterCommandWrite, frame: fr})
}

// kept holds which samples of a piece a group sends.
type kept struct {
	// from and to hold the samples when they follow each other.
	from, to int
	// apart holds the samples otherwise.
	apart []int
}

// keep returns the samples at stamps that g sends, and serves their slots.
func (g *group) keep(stamps telem.Series) kept {
	n := int(stamps.Len())
	if g.slot == 0 {
		return kept{to: n}
	}
	all := unsafe.CastSlice[byte, telem.TimeStamp](stamps.Data)
	if all[n-1] < g.served {
		return kept{}
	}
	var k kept
	for i := 0; i < n; i++ {
		if all[i] < g.served {
			i += sort.Search(n-i, func(j int) bool { return all[i+j] >= g.served })
			if i == n {
				break
			}
		}
		g.served = g.slot.End(all[i])
		switch {
		case k.len() == 0:
			k.from, k.to = i, i+1
		case k.apart == nil && k.to == i:
			k.to++
		default:
			if k.apart == nil {
				k.apart = lo.RangeFrom(k.from, k.to-k.from)
			}
			k.apart = append(k.apart, i)
		}
	}
	return k
}

func (k kept) len() int {
	if k.apart != nil {
		return len(k.apart)
	}
	return k.to - k.from
}

// of returns the samples of s in k.
func (k kept) of(s telem.Series) telem.Series {
	if k.apart == nil {
		if int64(k.to) < s.Len() {
			s, _ = s.SplitAt(int64(k.to))
		}
		if k.from > 0 {
			_, s = s.SplitAt(int64(k.from))
		}
		return s
	}
	return s.Pick(k.apart)
}

// fit opens the writer of w again when it cannot take the first of pieces: when that
// holds some of the channels of a time group, which it then splits, or a series of
// another data type or unit.
func (w *Writer) fit(ctx context.Context, pieces []*piece) error {
	var (
		p    = pieces[0]
		fits = lo.EveryBy(lo.Entries(p.series), func(
			e lo.Entry[channel.Key, telem.Series],
		) bool {
			return w.types[e.Key] == e.Value.DataType && w.units[e.Key] == e.Value.Unit
		})
	)
	groups := make([]channel.Keys, 0, len(w.groups))
	for _, g := range w.groups {
		held, rest := lo.FilterReject(g.keys, func(key channel.Key, _ int) bool {
			_, ok := p.series[key]
			return ok
		})
		for _, keys := range []channel.Keys{held, rest} {
			if len(keys) > 0 {
				groups = append(groups, keys)
			}
		}
	}
	if fits && len(groups) == len(w.groups) {
		return nil
	}
	if err := w.Close(); err != nil {
		return err
	}
	// An open takes round trips, so this one also fits the first series that each other
	// channel has in pieces.
	for _, later := range slices.Backward(pieces) {
		for key, s := range later.series {
			w.types[key], w.units[key] = s.DataType, s.Unit
		}
	}
	return w.reopen(ctx, groups)
}

// Skip makes w handle each time of through as if a later sample of its channel came: it
// gives the time from the last sample to OnSkip, and leaves out older samples.
func (w *Writer) Skip(through map[channel.Key]telem.TimeStamp) {
	var skipped []late.Fill
	for _, key := range slices.Sorted(maps.Keys(through)) {
		gap := w.from[key].Range(through[key])
		if gap.Start >= gap.End {
			continue
		}
		skipped = append(skipped, late.Fill{Channel: key, TimeRange: gap})
		w.from[key] = gap.End
	}
	if len(skipped) > 0 {
		w.cfg.OnSkip(skipped)
	}
}

// Positions returns, for each channel here, the time before which w handled every
// sample.
func (w *Writer) Positions() map[channel.Key]telem.TimeStamp {
	return maps.Clone(w.from)
}

// hold tells OnHold when g now holds another time of its copies.
func (w *Writer) hold(g *group, h Hold) {
	if g.hold != h {
		g.hold = h
		w.cfg.OnHold(g.keys, h)
	}
}

// makeRoom takes answers until there is room for the one to another request. It returns
// io.EOF when the writer on the other Core ended.
func (w *Writer) makeRoom() error {
	for len(w.commits)+len(w.endings) >= maxOpen {
		res, ok := <-w.answers
		if !ok {
			return io.EOF
		}
		w.Answer(res)
	}
	return nil
}

// Answers returns the channel of the answers of the other Core. The caller must give
// each one to Answer. It closes when the writer there ends, and Err then returns why. A
// Write can replace it.
func (w *Writer) Answers() <-chan Response { return w.answers }

// TakeAnswers gives Answer each answer that came so far. It returns io.EOF when the
// writer on the other Core ended.
func (w *Writer) TakeAnswers() error {
	for {
		select {
		case res, ok := <-w.answers:
			if !ok {
				return io.EOF
			}
			w.Answer(res)
		default:
			return nil
		}
	}
}

// Err returns what ended the writer on the other Core. Call it only after Answers
// closed. A Write or a Commit then fails with io.EOF.
func (w *Writer) Err() error {
	if errors.Is(w.failed, io.EOF) {
		return errClosed
	}
	return w.failed
}

// Commit asks the other Core to store what the Writer wrote. OnStore or OnRefuse gets
// the outcome from Answer.
func (w *Writer) Commit() error {
	if err := w.makeRoom(); err != nil {
		return err
	}
	c := commit{spans: w.written, begins: make(map[channel.Key]telem.TimeStamp)}
	for i, g := range w.groups {
		if g.begins != 0 {
			c.begins[g.clock], w.groups[i].begins = g.begins, 0
		}
	}
	w.commits = append(w.commits, c)
	w.written = make(map[channel.Key]telem.TimeRange)
	return w.stream.Send(Request{Command: framer.WriterCommandCommit})
}

// listen gives the answers of stream to answers until the stream ends.
func (w *Writer) listen(
	stream freighter.ClientStream[Request, Response],
	answers chan<- Response,
) {
	defer close(answers)
	for {
		res, err := w.receive(stream)
		if err != nil {
			w.failed = err
			return
		}
		answers <- res
	}
}

// Answer takes res, the next value of Answers.
func (w *Writer) Answer(res Response) {
	if res.Command == framer.WriterCommandEndDomain {
		w.answerEnd(res)
		return
	}
	if res.Command == framer.WriterCommandCommit {
		w.answerCommit(res)
	}
}

func (w *Writer) answerEnd(res Response) {
	clocks := w.endings[0]
	w.endings = w.endings[1:]
	if !res.Authorized {
		// The copies kept their domains, so the next write tries again.
		w.end(func(g group) bool { return slices.Contains(clocks, g.clock) })
		for i := range w.groups {
			g := &w.groups[i]
			if !slices.Contains(clocks, g.clock) {
				continue
			}
			g.begins = 0
			for _, c := range w.commits {
				delete(c.begins, g.clock)
			}
			w.hold(g, Hold{From: g.hold.From, Next: g.hold.From})
		}
		w.cfg.OnRefuse(res, nil)
	}
}

func (w *Writer) answerCommit(res Response) {
	c := w.commits[0]
	w.commits = w.commits[1:]
	if res.Authorized && !res.Unsaved {
		for i := range w.groups {
			g := &w.groups[i]
			w.hold(g, Hold{
				From: max(g.hold.From, c.begins[g.clock]), Next: g.hold.Next,
			})
		}
		w.cfg.OnStore(fillsOf(c.spans))
		return
	}
	w.end(func(g group) bool {
		_, refused := c.spans[g.keys[0]]
		return refused
	})
	w.cfg.OnRefuse(res, fillsOf(c.spans))
}

// end makes the next write end the domains of the groups for which ends returns true.
func (w *Writer) end(ends func(group) bool) {
	for i, g := range w.groups {
		w.groups[i].ends = g.ends || ends(g)
	}
}

// Close stores what the Writer wrote and waits until the writer closed. It returns what
// ended the writer before that. The spans of Unanswered went to no callback.
func (w *Writer) Close() error { return w.shut(w.Commit()) }

// Discard closes the writer without what the Writer wrote since the last Commit, and
// waits until it closed. A Write of a new stretch of a clock, or of other channels than
// before, commits what came before it. Discard returns what ended the writer before
// that.
func (w *Writer) Discard() error {
	w.written = make(map[channel.Key]telem.TimeRange)
	return w.shut(nil)
}

// shut closes the stream, unless err is why it ended, and takes the last answers.
func (w *Writer) shut(err error) error {
	if err == nil {
		err = w.stream.CloseSend()
	}
	for res := range w.answers {
		w.Answer(res)
	}
	if errors.Is(w.failed, io.EOF) && len(w.Unanswered()) == 0 {
		return errors.Skip(err, io.EOF)
	}
	return w.Err()
}

// Unanswered returns the span of each channel that the other Core has not said that it
// stores.
func (w *Writer) Unanswered() []late.Fill {
	fills := fillsOf(w.written)
	for _, c := range w.commits {
		fills = append(fills, fillsOf(c.spans)...)
	}
	return fills
}

func fillsOf(spans map[channel.Key]telem.TimeRange) []late.Fill {
	fills := make([]late.Fill, 0, len(spans))
	for _, key := range slices.Sorted(maps.Keys(spans)) {
		fills = append(fills, late.Fill{Channel: key, TimeRange: spans[key]})
	}
	return fills
}
