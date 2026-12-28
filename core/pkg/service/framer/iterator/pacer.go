// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package iterator

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"sync/atomic"

	"github.com/synnaxlabs/arc/join"
	stljoin "github.com/synnaxlabs/arc/stl/join"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/compiler"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer/calculation/calculator"
	"github.com/synnaxlabs/synnax/pkg/service/framer/internal/split"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
)

// maxClockChunk is the most samples of each channel that one step of a clock reads.
const maxClockChunk = 32768

// clock reads the stored channels on the same clocks for a history read that runs
// calculations.
type clock struct {
	// it is the iterator that reads the clock now: narrow, which reads chunks of the
	// chunk size of the read, or wide.
	it, narrow *framer.Iterator
	// wide reads chunks of maxClockChunk. It is nil until a Prev of AutoSpan needs it.
	wide *framer.Iterator
	keys channel.Keys
	// past is how far past a stamp the clock must read before the requested
	// calculations have their output at it.
	past telem.TimeSpan
	// through is the last stamp up to which the clock has read every sample of its
	// channels in the current pass.
	through telem.TimeStamp
	ended   bool
	// stamps holds the stamps of the samples of the clock's last chunk.
	stamps []telem.Series
}

// settled returns the last stamp whose output needs no later sample of the clock.
func (c *clock) settled() telem.TimeStamp { return c.through.Add(-c.past) }

// after returns t moved by span, or telem.TimeStampMax when that is past it.
func after(t telem.TimeStamp, span telem.TimeSpan) telem.TimeStamp {
	if t > telem.TimeStampMax.Add(-span) {
		return telem.TimeStampMax
	}
	return t.Add(span)
}

// step reads the next chunk of the clock's channels, and ends the clock when none
// remains. Cesium ends a chunk of each channel at the stamp of its next sample, and
// never splits a run of equal stamps, so the clock has read every sample before the
// earliest end of its channels' chunks.
func (c *clock) step() (framer.Frame, error) {
	if !c.it.Next(AutoSpan) {
		c.ended, c.stamps = true, nil
		return framer.Frame{}, c.it.Error()
	}
	fr := c.it.Value()
	c.stamps = c.stamps[:0]
	ends := make(map[channel.Key]telem.TimeStamp, len(c.keys))
	for key, s := range fr.Entries() {
		// A frame holds the stamps of a series under the key of its clock.
		if s.Clock == uint32(key) {
			c.stamps = append(c.stamps, s)
		}
		// The stamps of one clock can end before a chunk whose channel moved to
		// another clock.
		if slices.Contains(c.keys, key) {
			ends[key] = max(ends[key], s.TimeRange.End)
		}
	}
	through := telem.TimeStampMax
	for _, end := range ends {
		through = min(through, end)
	}
	if through == telem.TimeStampMax {
		c.ended = true
		return fr, nil
	}
	c.through = through - 1
	return fr, nil
}

// sampled returns true when the clock's last chunk holds a stamp in tr.
func (c *clock) sampled(tr telem.TimeRange) bool {
	for _, s := range c.stamps {
		n := int(s.Len())
		i := sort.Search(n, func(i int) bool {
			return s.ValueAt[telem.TimeStamp](i) >= tr.Start
		})
		if i < n && s.ValueAt[telem.TimeStamp](i) < tr.End {
			return true
		}
	}
	return false
}

// pacedModule is a calculation of a history read.
type pacedModule struct {
	compiler.Module
	// clocks holds the positions of the clocks of the stored channels at the end of the
	// module's chain.
	clocks []int
	// leads holds the positions of the clocks that give the module's output its stamps.
	leads []int
	// primaries holds the stored channels whose samples give the module's output its
	// stamps.
	primaries []channel.Channel
	// window is the longest duration of a windowed operation of the module.
	window telem.TimeSpan
	// inputs holds the channels whose values the module needs for an output.
	inputs []channel.Key
	// reads holds the positions of the modules whose output the module reads.
	reads []int
	// held holds the outputs of the modules that the module joins as inputs other than
	// its primary. They reach the module with their time from before its from, so its
	// join holds their samples there as it holds the samples that Load returns for a
	// stored input.
	held set.Set[channel.Key]
	// past is how far past the end of a read the modules that read this one need its
	// output.
	past telem.TimeSpan
	// from is the first stamp of the current pass that the module's join passes.
	from telem.TimeStamp
	// taken is the last stamp up to which the module's inputs are complete.
	taken telem.TimeStamp
	// started is true when numbering has the first output of the current pass on the
	// clock of the module itself, or when the module has no such clock.
	started bool
}

// stops returns how long the module waits past a stamp to find that an input stopped,
// before it gives its output there.
func (m *pacedModule) stops() telem.TimeSpan {
	if len(m.JoinInputs) > 0 && m.Primary == 0 {
		return join.Stop
	}
	return 0
}

// before returns how many samples of each input the module needs before the first stamp
// that its join passes.
func (m *pacedModule) before() int64 {
	if m.stops() > 0 {
		return join.LookBack
	}
	return 1
}

// pass is a read forward through the calculations from one start.
type pass struct {
	open bool
	done bool
	// start is the first stamp that the pass returns, end the stamp after its last, and
	// from the first stamp that it reads.
	start, end, from telem.TimeStamp
}

// pacer is a segment that runs the calculations of a history read. It reads the stored
// channels at the end of their chains with one iterator per clock, and steps the clock
// that has read the least time first, so each join has every input up to the stamps it
// passes. A pass ends when the clocks of the inputs that time the requested
// calculations end. Each request also goes to the stream of the requested stored
// channels, when there is one.
type pacer struct {
	confluence.AbstractUnarySink[Request]
	confluence.AbstractUnarySource[paced]
	framer *framer.Service
	cfg    pacerConfig
	// channels holds the stored channels at the end of the calculations' chains.
	channels map[channel.Key]channel.Channel
	// stored reads the requested stored channels, or is nil when the read requests
	// none.
	stored StreamIterator
	// storedPipe runs requests on stored while the pacer flows.
	storedPipe *framer.IteratorPipeline
	clocks     []*clock
	// leads holds the positions of the clocks of the inputs that time the requested
	// calculations.
	leads   []int
	modules []pacedModule
	calcs   []*calculator.Calculator
	// numbering is the one that the calculators of the read share.
	numbering *calculator.Numbering
	// keep holds the requested calculated channels, and untimed the ones among them
	// that the read takes with no time.
	keep, untimed set.Set[channel.Key]
	// hidden holds the own clocks of the untimed calculations. Their samples stay in
	// the frames until the alignments of the outputs are set.
	hidden channel.Keys
	// storedTimes holds the timestamp channels that the stored read sends. One can be
	// the clock of a calculation, and the pacer does not send its samples again.
	storedTimes channel.Keys
	// storedStamps holds the series of storedTimes that the stored read sent for the
	// current request.
	storedStamps framer.Frame
	bounds       telem.TimeRange
	// storedOnly makes each request run on the stored channels alone, and leaves the
	// calculations where they are. The Iterator of the read sets it between requests.
	storedOnly atomic.Bool
	// fill is the number of samples that a Prev of AutoSpan gives of each calculation,
	// or 0 when the read sets no chunk size.
	fill int64
	// wide is true when the chunks of the read are wide already.
	wide bool
	// cursor is where the next Next starts, and prevStart where the next Prev ends.
	cursor, prevStart telem.TimeStamp
	// apart is true once a Prev has given the newest samples of each calculation. Each
	// one is then at its own position, until a seek or SetBounds.
	apart bool
	// own holds a pacer for each requested calculation, which runs the requests while
	// apart is true. It is nil for a read of one calculation.
	own []*pacer
	// floor is the stamp before which no requested calculation has output. It is nil
	// until a Prev of AutoSpan reads it.
	floor *telem.TimeStamp
	// late is an error that a Prev found in older samples than those it gave. The next
	// Next or Prev returns it.
	late       error
	positioned bool
	// onSample is false after a seek until a Next or Prev moves the read to the nearest
	// sample of a primary input, as a seek of stored channels does.
	onSample bool
	valid    bool
	pass     pass
	// until is the last stamp that a join passes in the current request.
	until telem.TimeStamp
	// held is the last stamp before the samples that the running calculator has not
	// taken yet.
	held telem.TimeStamp
	// pending holds output past the end of the last Next with a span.
	pending framer.Frame
	err     error
}

type pacerConfig struct {
	framer *framer.Service
	// modules holds the calculations of the read in graph order.
	modules []compiler.Module
	// bases returns the stored channels at the end of the chain of a calculated
	// channel.
	bases func(channel.Key) ([]channel.Channel, error)
	// keep holds the requested calculated channels, and untimed the ones among them
	// that the read takes with no time.
	keep, untimed set.Set[channel.Key]
	// storedTimes holds the timestamp channels that the stored read sends.
	storedTimes channel.Keys
	bounds      telem.TimeRange
	chunkSize   int64
}

// openPacer opens a pacer with the clocks of cfg's calculations.
func openPacer(ctx context.Context, cfg pacerConfig) (_ *pacer, err error) {
	p := &pacer{
		framer:      cfg.framer,
		cfg:         cfg,
		keep:        cfg.keep,
		untimed:     cfg.untimed,
		bounds:      cfg.bounds,
		modules:     make([]pacedModule, len(cfg.modules)),
		held:        telem.TimeStampMax,
		storedTimes: cfg.storedTimes,
		fill:        max(0, cfg.chunkSize),
		wide:        cfg.chunkSize <= 0 || cfg.chunkSize >= maxClockChunk,
		// The pacers of one read share it, so that their frames can hold one another's
		// series.
		numbering: new(calculator.Numbering),
	}
	defer func() {
		if err != nil {
			err = errors.Combine(err, p.close(ctx))
		}
	}()
	for key := range cfg.untimed {
		p.hidden = append(p.hidden, compiler.OwnClock(key))
	}
	byOutput, groups, err := p.paceModules(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if err = p.openClocks(ctx, groups); err != nil {
		return nil, err
	}
	p.setLeads(byOutput)
	return p, nil
}

// openClocks opens a clock for the keys of each of groups. Call it after paceModules,
// which gives the modules that each clock must read past a stamp for.
func (p *pacer) openClocks(ctx context.Context, groups []channel.Keys) error {
	chunk := int64(maxClockChunk)
	if p.cfg.chunkSize > 0 {
		chunk = min(chunk, p.cfg.chunkSize)
	}
	past := p.reachPast(len(groups))
	for i, k := range groups {
		it, err := p.framer.OpenIterator(ctx, framer.IteratorConfig{
			Keys:      k,
			Bounds:    p.bounds,
			ChunkSize: chunk,
		})
		if err != nil {
			return err
		}
		p.clocks = append(p.clocks, &clock{it: it, narrow: it, keys: k, past: past[i]})
	}
	return nil
}

// setLeads sets the leads and the primaries of each module, and the leads of the pacer.
// byOutput holds the position of each module by its output.
func (p *pacer) setLeads(byOutput map[channel.Key]int) {
	clockOf := make(map[channel.Key]int, len(p.channels))
	for i, c := range p.clocks {
		for _, key := range c.keys {
			clockOf[key] = i
		}
	}
	leads := make(set.Set[int])
	for i := range p.modules {
		m := &p.modules[i]
		own, primaries := make(set.Set[int]), make(set.Set[channel.Key])
		p.addLeads(own, primaries, i, byOutput, clockOf)
		m.leads = own.Slice()
		for key := range primaries {
			m.primaries = append(m.primaries, p.channels[key])
		}
		if p.keep.Contains(m.Channel.Key()) {
			leads.Add(m.leads...)
		}
	}
	p.leads = leads.Slice()
	slices.Sort(p.leads)
}

// paceModules sets the stored channels of the pacer, and the clocks that each module of
// cfg reads, the window of its operations, and the modules that it reads and holds. It
// returns the position of each module by its output, and the keys of each clock.
func (p *pacer) paceModules(
	ctx context.Context,
	cfg pacerConfig,
) (map[channel.Key]int, []channel.Keys, error) {
	var (
		stored   channel.Keys
		users    = make(map[channel.Key][]int)
		byOutput = make(map[channel.Key]int, len(cfg.modules))
	)
	p.channels = make(map[channel.Key]channel.Channel)
	for i, mod := range cfg.modules {
		byOutput[mod.Channel.Key()] = i
		m := pacedModule{Module: mod}
		bases, err := cfg.bases(mod.Channel.Key())
		if err != nil {
			return nil, nil, err
		}
		for _, ch := range bases {
			if _, ok := p.channels[ch.Key()]; !ok {
				p.channels[ch.Key()] = ch
				stored = append(stored, ch.Key())
			}
			users[ch.Key()] = append(users[ch.Key()], i)
		}
		for _, op := range mod.Calculation.Operations {
			m.window = max(m.window, window(op))
		}
		resets := resetKeys(mod.Calculation.Operations)
		for key := range mod.Dependencies.Reads {
			if !resets.Contains(key) {
				m.inputs = append(m.inputs, key)
			}
		}
		p.addReads(&m, i, byOutput)
		p.modules[i] = m
	}
	if len(stored) == 0 {
		return byOutput, nil, nil
	}
	groups, err := cfg.framer.ClockGroups(ctx, stored, cfg.bounds)
	if err != nil {
		return nil, nil, err
	}
	for c, keys := range groups {
		for _, key := range keys {
			for _, i := range users[key] {
				if m := &p.modules[i]; !slices.Contains(m.clocks, c) {
					m.clocks = append(m.clocks, c)
				}
			}
		}
	}
	return byOutput, groups, nil
}

// reachPast sets the past of each module, and returns that of each of n clocks.
func (p *pacer) reachPast(n int) []telem.TimeSpan {
	clocks := make([]telem.TimeSpan, n)
	for i := range slices.Backward(p.modules) {
		m := &p.modules[i]
		past := m.past + m.stops()
		for _, j := range m.reads {
			p.modules[j].past = max(p.modules[j].past, past)
		}
		for _, c := range m.clocks {
			clocks[c] = max(clocks[c], past)
		}
	}
	return clocks
}

// addReads adds to m the positions of the modules before position i whose output m
// reads, and holds the output of each one that m joins as an input other than its
// primary.
func (p *pacer) addReads(m *pacedModule, i int, byOutput map[channel.Key]int) {
	joined := make(set.Set[channel.Key], len(m.JoinInputs))
	for _, in := range m.JoinInputs {
		if in.Key() != m.Primary {
			joined.Add(in.Key())
		}
	}
	for read := range m.Dependencies.Reads {
		j, ok := byOutput[read]
		if !ok || j >= i {
			continue
		}
		m.reads = append(m.reads, j)
		if joined.Contains(read) {
			if m.held == nil {
				m.held = make(set.Set[channel.Key])
			}
			m.held.Add(read)
		}
	}
}

// heldIn returns the outputs that m holds and the clock of each of their series in fr.
func (m *pacedModule) heldIn(fr framer.Frame) set.Set[channel.Key] {
	held := m.held.Copy()
	for key := range m.held {
		for _, s := range fr.Get(key).Series {
			held.Add(channel.Key(s.Clock))
		}
	}
	return held
}

// window returns the duration of op's window, or zero when op has none.
func window(op calculation.Operation) telem.TimeSpan {
	var w calculation.Window
	switch v := op.Variant.(type) {
	case calculation.MinOperation:
		w = v.Window
	case calculation.MaxOperation:
		w = v.Window
	case calculation.AvgOperation:
		w = v.Window
	case calculation.DerivativeOperation:
	default:
		panic(fmt.Sprintf("operation of unknown variant %T", op.Variant))
	}
	if w.Duration == nil {
		return 0
	}
	return *w.Duration
}

// addLeads adds to leads the clocks of the inputs that time the module at position i,
// and to primaries their stored channels: its primary, or with no primary each input
// that it joins, or else the inputs that reset no operation. A calculated input adds
// its own leads. A module whose inputs give none adds every clock of its chain.
func (p *pacer) addLeads(
	leads set.Set[int],
	primaries set.Set[channel.Key],
	i int,
	byOutput map[channel.Key]int,
	clockOf map[channel.Key]int,
) {
	m := p.modules[i]
	var inputs []channel.Key
	switch {
	case m.Primary != 0:
		inputs = []channel.Key{m.Primary}
	case len(m.JoinInputs) > 0:
		for _, in := range m.JoinInputs {
			inputs = append(inputs, in.Key())
		}
	default:
		resets := resetKeys(m.Calculation.Operations)
		for key := range m.Dependencies.Reads {
			if !resets.Contains(key) {
				inputs = append(inputs, key)
			}
		}
	}
	added := false
	for _, in := range inputs {
		if j, ok := byOutput[in]; ok {
			p.addLeads(leads, primaries, j, byOutput, clockOf)
			added = true
			continue
		}
		if c, ok := clockOf[in]; ok {
			leads.Add(c)
			primaries.Add(in)
			added = true
		}
	}
	if !added {
		leads.Add(m.clocks...)
	}
}

// resetKeys returns the channels that reset an operation of ops.
func resetKeys(ops []calculation.Operation) set.Set[channel.Key] {
	resets := make(set.Set[channel.Key])
	for _, op := range ops {
		var w calculation.Window
		switch v := op.Variant.(type) {
		case calculation.MinOperation:
			w = v.Window
		case calculation.MaxOperation:
			w = v.Window
		case calculation.AvgOperation:
			w = v.Window
		}
		if w.Reset != nil {
			resets.Add(*w.Reset)
		}
	}
	return resets
}

// Flow implements confluence.Segment.
func (p *pacer) Flow(sCtx signal.Context, opts ...confluence.Option) {
	opts = append(opts, confluence.DeferErr(func() error {
		if err := p.close(sCtx); err != nil {
			return err
		}
		return p.err
	}))
	o := confluence.NewOptions(opts)
	o.AttachClosables(p.Out)
	if p.stored != nil {
		req := confluence.NewStream[Request]()
		res := confluence.NewStream[Response]()
		p.stored.InFrom(req)
		p.stored.OutTo(res)
		storedCtx, cancel := signal.WithCancel(sCtx)
		p.stored.Flow(storedCtx, confluence.CloseOutputInletsOnExit())
		p.storedPipe = &framer.IteratorPipeline{
			Requests:  req,
			Responses: res,
			Shutdown:  cancel,
			WaitGroup: storedCtx,
		}
	}
	sCtx.Go(func(ctx context.Context) error {
		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case req, ok := <-p.In.Outlet():
				if !ok {
					return nil
				}
				if err := p.exec(ctx, req); err != nil {
					return err
				}
			}
		}
	}, o.Signal...)
}

// exec runs req on the stored channels and the calculations, and sends their data
// responses, then one ack.
func (p *pacer) exec(ctx context.Context, req Request) error {
	send := func(fr framer.Frame) error {
		if fr.Count() == 0 {
			return nil
		}
		res := paced{
			Variant: ResponseVariantData,
			Command: req.Command,
			Frame:   fr,
			hidden:  p.hidden,
		}
		res.alignments, res.visits = p.numbering.Alignments(fr)
		return signal.SendUnderContext(ctx, p.Out.Inlet(), res)
	}
	ack := Response{Variant: ResponseVariantAck, Command: req.Command}
	p.storedStamps = framer.Frame{}
	if p.storedPipe != nil {
		clocks := set.New(p.storedTimes...)
		stored := p.storedPipe.ExecFunc(req, func(res Response) error {
			if len(clocks) > 0 {
				p.storedStamps = p.storedStamps.Extend(res.Frame.KeepKeys(clocks))
			}
			return send(res.Frame)
		})
		ack.Ack, ack.Error = stored.Ack, stored.Error
	}
	var (
		ok  bool
		err error
	)
	if !p.storedOnly.Load() {
		ok, err = p.run(ctx, req, send)
	}
	if err != nil && p.err == nil {
		p.err = err
	}
	ack.Ack = ack.Ack || ok
	if req.Command == CommandError {
		ack.Error = errors.Combine(ack.Error, p.err)
	} else if p.err != nil {
		ack.Ack = false
	}
	if !p.open() {
		p.numbering.Forget()
	}
	return signal.SendUnderContext(ctx, p.Out.Inlet(), paced{Response: ack})
}

// open reports whether p or a pacer that it owns has an open pass.
func (p *pacer) open() bool {
	return p.pass.open || slices.ContainsFunc(p.own, (*pacer).open)
}

// run runs req on the calculations, and gives send each frame of their output. It
// returns the ack of the calculations.
func (p *pacer) run(
	ctx context.Context,
	req Request,
	send func(framer.Frame) error,
) (bool, error) {
	var (
		ok  bool
		err error
	)
	switch req.Command {
	case CommandSeekFirst:
		ok, err = p.seek(p.bounds.Start, p.bounds)
	case CommandSeekGE:
		ok, err = p.seek(req.Stamp, telem.TimeRange{
			Start: max(req.Stamp, p.bounds.Start),
			End:   p.bounds.End,
		})
	case CommandSeekLast:
		ok, err = p.seek(p.bounds.End, p.bounds)
	case CommandSeekLE:
		ok, err = p.seek(req.Stamp, telem.TimeRange{
			Start: p.bounds.Start,
			End:   min(req.Stamp, p.bounds.End-1) + 1,
		})
	case CommandNext:
		if err = p.failed(); err != nil {
			return false, err
		}
		ok, err = p.move(ctx, req, send)
	case CommandPrev:
		if err = p.failed(); err != nil {
			return false, err
		}
		if req.Span == AutoSpan && p.fill > 0 && p.positioned && !p.apart {
			if err = p.part(ctx); err != nil {
				return false, err
			}
		}
		ok, err = p.move(ctx, req, send)
	case CommandSetBounds:
		p.bounds, p.positioned, p.pass, p.pending = req.Bounds, false, pass{}, framer.Frame{}
		p.apart, p.floor, p.late = false, nil, nil
		p.clearErr()
		ok = true
	case CommandValid:
		return p.positioned && p.valid, nil
	case CommandError:
		return p.err == nil, nil
	default:
		return false, errors.Newf("unknown iterator command %v", req.Command)
	}
	// A seek leaves no data in view, as it does for stored channels.
	moved := req.Command == CommandNext || req.Command == CommandPrev
	p.valid = moved && ok && err == nil
	if p.valid {
		p.clearLateClocks()
	}
	return ok, err
}

// move runs the Next or the Prev req on the pacer, or on the pacer of each requested
// calculation while each one is at its own position.
func (p *pacer) move(
	ctx context.Context,
	req Request,
	send func(framer.Frame) error,
) (bool, error) {
	if p.apart && p.own != nil {
		return p.runOwn(ctx, req, send)
	}
	if req.Command == CommandPrev {
		return p.prev(ctx, req.Span, send)
	}
	return p.next(ctx, req.Span, send)
}

// clearErr clears the error of the pacer and of each clock, so that Close does not
// return a fault that a seek or SetBounds has cleared. A clock keeps the error of a
// read only when the pacer does, so a pacer with no error has no clock to clear.
func (p *pacer) clearErr() {
	if p.err == nil {
		return
	}
	p.err = nil
	p.clearClocks()
	for _, o := range p.own {
		o.err = nil
		o.clearClocks()
	}
}

// clearLateClocks clears the clocks that a late error stopped, so that Close does not
// return it after a read that gave its values.
func (p *pacer) clearLateClocks() {
	if p.late != nil {
		p.clearClocks()
	}
	for _, o := range p.own {
		o.clearLateClocks()
	}
}

// clearClocks clears the read error of each clock.
func (p *pacer) clearClocks() {
	for _, c := range p.clocks {
		c.narrow.SetBounds(p.bounds)
		if c.wide != nil {
			c.wide.SetBounds(p.bounds)
		}
	}
}

// seek clears the error of the pacer, moves the read to at, held within the bounds, and
// closes the open pass. It returns true when a primary input has samples in tr.
func (p *pacer) seek(at telem.TimeStamp, tr telem.TimeRange) (bool, error) {
	p.clearErr()
	at = min(max(at, p.bounds.Start), p.bounds.End)
	p.cursor, p.prevStart, p.positioned, p.onSample = at, at, true, false
	p.pass, p.pending, p.apart, p.floor = pass{}, framer.Frame{}, false, nil
	p.late = nil
	if tr.Span() <= 0 {
		return false, nil
	}
	for _, l := range p.leads {
		it := p.clocks[l].it
		if it.SetBounds(tr) && it.SeekFirst() {
			return true, nil
		}
		if err := it.Error(); err != nil {
			return false, err
		}
	}
	return false, nil
}

// next runs a Next of span from the cursor. A fixed span gives the output of the stamps
// before its end, and keeps the rest for the next call. It returns true when a primary
// input has samples in the span, as a stored channel does, though a join can drop their
// output. AutoSpan steps until a primary input has stepped and the output of that step
// is complete.
func (p *pacer) next(
	ctx context.Context,
	span telem.TimeSpan,
	send func(framer.Frame) error,
) (bool, error) {
	if !p.positioned {
		return false, nil
	}
	if p.cursor >= p.bounds.End {
		p.prevStart = p.bounds.End
		return false, nil
	}
	start := p.cursor
	if !p.onSample {
		first, found, err := p.leadChunks(
			ctx,
			telem.TimeRange{Start: p.cursor, End: p.bounds.End},
			true,
			1,
		)
		if err != nil || !found {
			return false, err
		}
		if start = first.Start; span != AutoSpan {
			p.cursor = start
		}
	}
	p.onSample, p.prevStart = true, start
	if !p.pass.open {
		if err := p.openPass(ctx, p.cursor, p.bounds.End); err != nil {
			return false, err
		}
	}
	if span == AutoSpan {
		return p.nextAuto(ctx, send)
	}
	return p.nextSpan(ctx, span, send)
}

// nextSpan steps until the output of the stamps before the end of span is complete, or
// until the pass ends. It keeps the output past that end for the next call.
func (p *pacer) nextSpan(
	ctx context.Context,
	span telem.TimeSpan,
	send func(framer.Frame) error,
) (bool, error) {
	end := min(p.cursor.Add(span), p.bounds.End)
	p.until = end - 1
	// The joins pass the samples that the last request's until held back.
	out, err := p.calculate(ctx, framer.Frame{})
	if err != nil {
		return false, err
	}
	var (
		stretch = telem.TimeRange{Start: p.cursor, End: end}
		sent    bool
		sampled = slices.ContainsFunc(p.leads, func(l int) bool {
			return p.clocks[l].sampled(stretch)
		})
		lead int
	)
	for {
		now, later := split.At(frame.Merge([]framer.Frame{p.pending, out}), end)
		p.pending = later
		if err = p.emit(now, &sent, send); err != nil {
			return false, err
		}
		if p.pass.done || p.reached(end-1) {
			break
		}
		if out, lead, err = p.step(ctx); err != nil {
			return false, err
		}
		sampled = sampled || (lead >= 0 && p.clocks[lead].sampled(stretch))
	}
	p.cursor = end
	return sent || sampled, nil
}

// nextAuto steps until the output holds samples, a primary input has stepped, and every
// clock has read through that step, or until the pass ends.
func (p *pacer) nextAuto(
	ctx context.Context,
	send func(framer.Frame) error,
) (bool, error) {
	p.until = telem.TimeStampMax
	out, err := p.calculate(ctx, framer.Frame{})
	if err != nil {
		return false, err
	}
	var (
		outs    = []framer.Frame{p.pending, out}
		count   = p.pending.Count() + out.Count()
		through = telem.TimeStampMax
		stepped bool
	)
	p.pending = framer.Frame{}
	for !p.pass.done && (!stepped || count == 0 || !p.reached(through)) {
		out, lead, err := p.step(ctx)
		if err != nil {
			return false, err
		}
		outs, count = append(outs, out), count+out.Count()
		if lead >= 0 {
			stepped, through = true, p.clocks[lead].settled()
		}
	}
	p.cursor = p.bounds.End
	for _, c := range p.clocks {
		if !c.ended {
			p.cursor = min(p.cursor, c.settled()+1)
		}
	}
	var sent bool
	err = p.emit(frame.Merge(outs), &sent, send)
	return sent, err
}

// prev runs a Prev of span from prevStart, and moves prevStart to the start of what it
// read. A fixed span returns true when a primary input has samples in it, as Next does.
func (p *pacer) prev(
	ctx context.Context,
	span telem.TimeSpan,
	send func(framer.Frame) error,
) (bool, error) {
	if !p.positioned {
		return false, nil
	}
	// A Prev that reads nothing opens no pass of its own, so the next Next would go on
	// with the one before it.
	p.pass, p.pending = pass{}, framer.Frame{}
	if p.prevStart <= p.bounds.Start {
		p.cursor = p.bounds.Start
		return false, nil
	}
	if span == AutoSpan {
		return p.prevAuto(ctx, send)
	}
	end := p.prevStart
	if !p.onSample {
		last, found, err := p.leadChunks(
			ctx,
			telem.TimeRange{Start: p.bounds.Start, End: end},
			false,
			1,
		)
		if err != nil || !found {
			return false, err
		}
		end = last.End
	}
	var (
		tr   = telem.TimeRange{Start: max(p.bounds.Start, end.Add(-span)), End: end}
		sent bool
	)
	sampled, err := p.readPass(ctx, tr, func(out framer.Frame) error {
		return p.emit(out, &sent, send)
	})
	if err != nil {
		return false, err
	}
	p.prevStart, p.cursor, p.onSample = tr.Start, tr.End, true
	return sent || sampled, nil
}

// widen has each clock read wide chunks, until narrow.
func (p *pacer) widen(ctx context.Context) error {
	if p.wide {
		return nil
	}
	for _, c := range p.clocks {
		if c.wide == nil {
			var err error
			if c.wide, err = p.framer.OpenIterator(ctx, framer.IteratorConfig{
				Keys:      c.keys,
				Bounds:    p.bounds,
				ChunkSize: maxClockChunk,
			}); err != nil {
				return err
			}
		}
		c.it = c.wide
	}
	return nil
}

// narrow has each clock read chunks of the chunk size of the read.
func (p *pacer) narrow() {
	for _, c := range p.clocks {
		c.it = c.narrow
	}
}

// readPass runs one pass over tr and gives f the output of each step. It returns true
// when a primary input has samples in tr.
func (p *pacer) readPass(
	ctx context.Context,
	tr telem.TimeRange,
	f func(framer.Frame) error,
) (bool, error) {
	if err := p.openPass(ctx, tr.Start, tr.End); err != nil {
		return false, err
	}
	p.until = telem.TimeStampMax
	var sampled bool
	for !p.pass.done {
		out, lead, err := p.step(ctx)
		if err != nil {
			return false, err
		}
		sampled = sampled || (lead >= 0 && p.clocks[lead].sampled(tr))
		if err = f(out); err != nil {
			return false, err
		}
	}
	p.pass = pass{}
	return sampled, nil
}

// leadChunks reads up to n chunks at the start of tr from the clock of each primary
// input, or at its end when forward is false. It returns the earliest start and the
// latest end of those chunks, or false when no such clock has samples in tr. Of a read
// back, it returns the start of the clock that starts last: an input that has not
// changed for a day must not make a read of the last values take the day.
func (p *pacer) leadChunks(
	ctx context.Context,
	tr telem.TimeRange,
	forward bool,
	n int,
) (telem.TimeRange, bool, error) {
	var (
		chunks = telem.TimeRange{Start: telem.TimeStampMax, End: telem.TimeStampMin}
		found  bool
	)
	for _, l := range p.leads {
		it := p.clocks[l].it
		seek, move := it.SeekLast, it.Prev
		if forward {
			seek, move = it.SeekFirst, it.Next
		}
		start := telem.TimeStampMax
		ok := it.SetBounds(tr) && seek()
		for i := 0; ok && i < n; i++ {
			if err := ctx.Err(); err != nil {
				return telem.TimeRange{}, false, err
			}
			if ok = move(AutoSpan); !ok {
				break
			}
			for _, s := range it.Value().SeriesSlice() {
				if s.Len() > 0 {
					start = min(start, s.TimeRange.Start)
					chunks.End = max(chunks.End, s.TimeRange.End)
					found = true
				}
			}
		}
		if err := it.Error(); err != nil {
			return telem.TimeRange{}, false, err
		}
		if start == telem.TimeStampMax {
			continue
		}
		if forward || chunks.Start == telem.TimeStampMax {
			chunks.Start = min(chunks.Start, start)
		} else {
			chunks.Start = max(chunks.Start, start)
		}
	}
	return chunks, found, nil
}

// emit sends fr, kept to the requested calculations, and sets sent when it holds
// samples.
func (p *pacer) emit(fr framer.Frame, sent *bool, send func(framer.Frame) error) error {
	if p.apart {
		fr = p.withStamps(fr)
	} else {
		fr = fr.KeepTimed(p.keep, p.untimed, p.hidden).ExcludeKeys(p.storedTimes)
	}
	if fr.Count() == 0 {
		return nil
	}
	*sent = true
	return send(fr)
}

// openPass opens new calculators for a pass that returns the output from start to end.
// A module starts no later than each module that reads it, and early enough to give the
// outputs before the from of each module that holds it which that one needs. A module
// with a windowed operation then starts at the start of the window that holds that
// stamp. Each clock reads from the earliest from of the modules whose chains hold it.
func (p *pacer) openPass(ctx context.Context, start, end telem.TimeStamp) error {
	if err := p.closeCalculators(ctx); err != nil {
		return err
	}
	p.pending = framer.Frame{}
	from, err := p.startModules(ctx, start)
	if err != nil {
		return err
	}
	if err = p.startClocks(end); err != nil {
		return err
	}
	if err = p.openCalculators(ctx, end); err != nil {
		return err
	}
	p.pass = pass{open: true, start: start, end: end, from: from}
	p.finish()
	return nil
}

// startModules sets the from of each module for a pass that returns the output from
// start, and returns the earliest one.
func (p *pacer) startModules(
	ctx context.Context,
	start telem.TimeStamp,
) (telem.TimeStamp, error) {
	for i := range p.modules {
		m := &p.modules[i]
		m.from, m.started = start, m.Clock != compiler.OwnClock(m.Channel.Key())
	}
	from := start
	for i := len(p.modules) - 1; i >= 0; i-- {
		m := &p.modules[i]
		if m.window > 0 {
			m.from -= m.from % telem.TimeStamp(m.window)
		}
		for _, j := range m.reads {
			u, back := &p.modules[j], m.from
			if m.held.Contains(u.Channel.Key()) {
				var err error
				if back, err = p.lookBack(ctx, u, m.from, m.before()); err != nil {
					return 0, err
				}
			}
			u.from = min(u.from, back)
		}
		from = min(from, m.from)
	}
	return from, nil
}

// startClocks moves each clock to the earliest from of the modules whose chains hold
// it, for a pass that returns the output before end.
func (p *pacer) startClocks(end telem.TimeStamp) error {
	earliest := make([]telem.TimeStamp, len(p.clocks))
	for i := range earliest {
		earliest[i] = telem.TimeStampMax
	}
	for i := range p.modules {
		m := &p.modules[i]
		for _, c := range m.clocks {
			earliest[c] = min(earliest[c], m.from)
		}
	}
	for i, c := range p.clocks {
		c.through, c.ended, c.stamps = earliest[i]-1, false, nil
		if !c.it.SetBounds(telem.TimeRange{
			Start: earliest[i],
			End:   after(end, c.past),
		}) || !c.it.SeekFirst() {
			if err := c.it.Error(); err != nil {
				return err
			}
			c.ended = true
		}
	}
	return nil
}

// openCalculators opens the calculator of each module for a pass that returns the
// output before end.
func (p *pacer) openCalculators(ctx context.Context, end telem.TimeStamp) error {
	for i := range p.modules {
		m := &p.modules[i]
		calc, err := calculator.Open(ctx, calculator.Config{
			Module: m.Module,
			Load:   p.load,
			History: &calculator.History{
				Numbering: p.numbering,
				From:      m.from,
				To:        after(end, m.past),
				Until:     p.untilOf(m),
			},
		})
		if err != nil {
			return err
		}
		p.calcs = append(p.calcs, calc)
	}
	return nil
}

// untilOf returns the Until of the calculator of m: the last stamp up to which its
// inputs are complete, capped at what the request's until needs.
func (p *pacer) untilOf(m *pacedModule) func() telem.TimeStamp {
	return func() telem.TimeStamp { return min(m.taken, p.held) }
}

// take sets the taken of each module: the last stamp that every clock of its chain that
// has not ended has read, and that the output of each module that it reads is complete
// through. It caps them at what the request's until needs.
func (p *pacer) take() {
	for i := range p.modules {
		m := &p.modules[i]
		m.taken = after(p.until, m.past+m.stops())
		for _, c := range m.clocks {
			if cl := p.clocks[c]; !cl.ended {
				m.taken = min(m.taken, cl.through)
			}
		}
		for _, j := range m.reads {
			given := p.modules[j].taken
			if given != telem.TimeStampMax {
				given = given.Add(-p.modules[j].stops())
			}
			m.taken = min(m.taken, given)
		}
	}
}

// lookBack returns a stamp early enough for u to give n outputs before at, when its
// inputs have as many samples there: the latest of the n-th last stamps of the stored
// channels that time it, since the input with that stamp is the fastest. It returns at
// when none of them has a sample before at.
func (p *pacer) lookBack(
	ctx context.Context,
	u *pacedModule,
	at telem.TimeStamp,
	n int64,
) (telem.TimeStamp, error) {
	if u.stops() > 0 {
		// An input that leads can be 1.4 times slower than the fastest.
		n += n / 2
	}
	back, found := telem.TimeStampMin, false
	for _, ch := range u.primaries {
		parts, err := calculation.SamplesBefore(ctx, p.framer, ch, at, n)
		if err != nil {
			return 0, err
		}
		left := n
		for i, part := range slices.Backward(parts) {
			if size := part.Time.Len(); i > 0 && size < left {
				left -= size
				continue
			}
			first := max(part.Time.Len()-left, 0)
			back = max(back, part.Time.ValueAt[telem.TimeStamp](int(first)))
			found = true
			break
		}
	}
	if !found {
		return at, nil
	}
	return back, nil
}

// load is the Load of a calculator, which takes the last sample before a history read.
func (p *pacer) load(
	ctx context.Context,
	ch channel.Channel,
	_, before telem.TimeStamp,
	count int64,
) ([]stljoin.Part, error) {
	return calculation.SamplesBefore(ctx, p.framer, ch, before, count)
}

// step reads the next chunk of the clock that has settled the least time, runs the
// calculators on it, and returns their output for the pass. It also returns the
// position of the clock when it is the clock of a primary input that read samples, and
// -1 otherwise.
func (p *pacer) step(ctx context.Context) (framer.Frame, int, error) {
	if err := ctx.Err(); err != nil {
		return framer.Frame{}, -1, err
	}
	next := -1
	for i, c := range p.clocks {
		if !c.ended && (next < 0 || c.settled() < p.clocks[next].settled()) {
			next = i
		}
	}
	var (
		fr   framer.Frame
		lead = -1
		err  error
	)
	if next >= 0 {
		if fr, err = p.clocks[next].step(); err != nil {
			return framer.Frame{}, -1, err
		}
		if fr.Count() > 0 && slices.Contains(p.leads, next) {
			lead = next
		}
	}
	p.finish()
	out, err := p.calculate(ctx, fr)
	return out, lead, err
}

// finish ends the pass once every clock in leads has ended: each other clock ends once
// it has settled the last stamp of those clocks.
func (p *pacer) finish() {
	last := telem.TimeStamp(-1)
	for _, l := range p.leads {
		if !p.clocks[l].ended {
			return
		}
		last = max(last, p.clocks[l].through)
	}
	done := true
	for _, c := range p.clocks {
		if !c.ended && c.settled() >= last {
			c.ended = true
		}
		done = done && c.ended
	}
	p.pass.done = done
}

// reached returns true when every clock has ended or settled stamp.
func (p *pacer) reached(stamp telem.TimeStamp) bool {
	for _, c := range p.clocks {
		if !c.ended && c.settled() < stamp {
			return false
		}
	}
	return true
}

// calculate runs each calculator on fr in graph order, and returns the series that the
// requested calculations wrote within the pass: their outputs and the time of each
// output under its clock. A module that starts after the pass reads none of fr before
// its start, except the modules that it holds.
func (p *pacer) calculate(ctx context.Context, fr framer.Frame) (framer.Frame, error) {
	p.take()
	var out calculator.Output
	for i, c := range p.calcs {
		var (
			in   = fr
			m    = &p.modules[i]
			kept = p.keep.Contains(m.Channel.Key())
		)
		if m.from > p.pass.from {
			held := m.heldIn(fr)
			_, in = split.At(fr.ExcludeKeys(held.Slice()), m.from)
			if len(held) > 0 {
				in = in.Extend(fr.KeepKeys(held))
			}
		}
		// A calculated input can have a series for each sample, so nothing here may
		// look through all of them for each layer.
		layers := split.NewLayers(in, m.Dependencies.Reads)
		for now, next, ok := layers.Next(); ok; now, next, ok = layers.Next() {
			if p.held = telem.TimeStampMax; next != telem.TimeStampMax {
				p.held = next - 1
			}
			var (
				from = len(fr.RawKeys())
				err  error
			)
			if fr, _, err = c.Next(ctx, now, fr); err != nil {
				return framer.Frame{}, err
			}
			m.started = m.started ||
				p.numbering.Start(uint32(m.Clock), fr, from, p.pass.start)
			if kept {
				out.Append(c, fr, from)
			}
		}
		p.held = telem.TimeStampMax
	}
	given := out.Frame()
	if p.pass.from < p.pass.start {
		_, given = split.At(given, p.pass.start)
	}
	// A clock that a calculation reads past the end can also time another one, and an
	// output at a stamp that repeats moves past it.
	given, _ = split.At(given, p.pass.end)
	return given, nil
}

func (p *pacer) closeCalculators(ctx context.Context) error {
	var err error
	for _, c := range p.calcs {
		err = errors.Join(err, c.Close(ctx))
	}
	p.calcs = p.calcs[:0]
	return err
}

// close closes the calculators on ctx, the clocks, and the stream of the stored
// channels. When none of them holds an error, it returns the error of the pacer.
func (p *pacer) close(ctx context.Context) error {
	err := p.closeCalculators(ctx)
	for _, c := range p.clocks {
		err = errors.Join(err, c.narrow.Close())
		if c.wide != nil {
			err = errors.Join(err, c.wide.Close())
		}
	}
	for _, o := range p.own {
		err = errors.Join(err, o.close(ctx))
	}
	if p.storedPipe != nil {
		err = errors.Join(err, p.storedPipe.Close())
	}
	return errors.Combine(err, p.err)
}
