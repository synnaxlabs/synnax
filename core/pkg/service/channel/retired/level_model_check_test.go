// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// cspell:ignore dxswne strig

package retired_test

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"math/rand/v2"
	"regexp"
	"slices"
	"strconv"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/runtime/node"
	"github.com/synnaxlabs/arc/runtime/scheduler"
	"github.com/synnaxlabs/arc/stl/channels"
	"github.com/synnaxlabs/arc/stl/constant"
	"github.com/synnaxlabs/arc/stl/control"
	stlerrors "github.com/synnaxlabs/arc/stl/errors"
	stlmath "github.com/synnaxlabs/arc/stl/math"
	"github.com/synnaxlabs/arc/stl/op"
	"github.com/synnaxlabs/arc/stl/selector"
	"github.com/synnaxlabs/arc/stl/series"
	"github.com/synnaxlabs/arc/stl/stable"
	"github.com/synnaxlabs/arc/stl/stateful"
	stlstrings "github.com/synnaxlabs/arc/stl/strings"
	"github.com/synnaxlabs/arc/stl/time"
	"github.com/synnaxlabs/arc/stl/variable"
	"github.com/synnaxlabs/arc/stl/wasm"
	symtestutil "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/retired"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/tetratelabs/wazero"
)

const (
	ai2 channel.Key = iota + 100
	vent
	c0
	c1
	c2
	// ventTime times vent.
	ventTime
	// flag is virtual.
	flag
)

// levelUsers are the data channels that daq_time can time.
var levelUsers = []retired.User{
	{Key: ai0, Path: "ai_0", Last: 5},
	{Key: ai1, Path: "rig.ai 1", Last: 9},
	{Key: ai2, Path: "ai_2", Last: 7},
}

// levelCluster is the channels of a cluster before and after the upgrade.
type levelCluster struct {
	before, after symtestutil.StaticResolver
	clocks        []levelClock
}

// levelClock is a time channel with its data channels.
type levelClock struct {
	key   channel.Key
	users []retired.User
}

var ventClock = levelClock{
	key: ventTime, users: []retired.User{{Key: vent, Path: "vent", Last: 3}},
}

// levelNames are the channels before and after the upgrade.
var levelNames = symtestutil.StaticResolver{
	channelSymbol("trig", trig, types.F64()),
	channelSymbol("ai_0", ai0, types.F64()),
	channelSymbol("rig.ai 1", ai1, types.F64()),
	channelSymbol("ai_2", ai2, types.F64()),
	channelSymbol("vent", vent, types.F64()),
	channelSymbol("c_0", c0, types.U8()),
	channelSymbol("c_1", c1, types.U8()),
	channelSymbol("c_2", c2, types.U8()),
	channelSymbol("flag", flag, types.U8()),
}

// levelNamesBefore are the channels before the upgrade.
var levelNamesBefore = levelNames.With(
	channelSymbol("daq_time", daqTime, types.TimeStamp()),
).With(
	channelSymbol("vent_time", ventTime, types.TimeStamp()),
)

// levelCall is a call of set_authority that acted.
type levelCall struct {
	// key is the channel of the call, or 0 for every channel.
	key   channel.Key
	level int
	// trigger tells the stage of the call and what makes it.
	trigger string
	// start is true for a call with no trigger, which acts at the start of its stage
	// or as a step of its sequence.
	start bool
}

// levelNode tells act each call of a set_authority node when it acts.
type levelNode struct {
	node.Node
	auth *control.ProgramState
	act  func(control.AuthorityChange)
}

func (n levelNode) Next(ctx node.Context) {
	n.Node.Next(ctx)
	for _, c := range n.auth.Flush() {
		n.act(c)
	}
}

// levelProgram executes a program with the real compiler and scheduler, and keeps its
// calls of set_authority.
type levelProgram struct {
	prog  arc.Program
	sched *scheduler.Scheduler
	state *channels.ProgramState
	time  *time.Host
	types map[channel.Key]telem.DataType
	calls []levelCall
	// setters are the nodes that set a level, and acted those that did.
	setters, acted set.Set[string]
	at             telem.TimeStamp
	next           telem.Alignment
}

func openLevelProgram(
	ctx context.Context,
	text string,
	names symtestutil.StaticResolver,
) *levelProgram {
	GinkgoHelper()
	prog, err := arc.CompileText(ctx, arc.Text{Raw: text}, symtestutil.NewRoot(names))
	Expect(err).ToNot(HaveOccurred(), text)
	p := &levelProgram{
		prog:    prog,
		at:      telem.SecondTS,
		types:   make(map[channel.Key]telem.DataType),
		setters: make(set.Set[string]),
		acted:   make(set.Set[string]),
	}
	outputs := set.New(slices.Collect(maps.Keys(p.writes()))...)
	digests := make([]channels.Digest, len(names))
	for i, sym := range names {
		dt := MustBeOK(sym.Type.Unwrap().ToTelem())
		p.types[channel.Key(sym.ID)] = dt
		digests[i] = channels.Digest{
			Key: uint32(sym.ID), Name: sym.Name, DataType: dt, Virtual: true,
		}
	}
	p.state = channels.NewProgramState(
		digests, channels.NewGroups(digests, outputs, prog.TimeGroups),
	)
	auth := &control.ProgramState{}
	factory := p.open(ctx, auth)
	var (
		state  = MustSucceed(node.New(prog.IR))
		scopes = make(map[string]string)
		nodes  = make(map[string]node.Node, len(prog.Nodes))
	)
	scopesOf(prog.Root, "", scopes)
	for _, n := range prog.Nodes {
		created, err := factory.Create(node.Config{
			Node: n, Program: prog, State: state.Node(n.Key),
		})
		Expect(err).ToNot(HaveOccurred(), "node %s of\n%s", n.Key, text)
		if strings.HasSuffix(n.Type, "set_authority") {
			trigger, start := p.trigger(n.Key, scopes[n.Key])
			p.setters.Add(n.Key)
			created = levelNode{
				Node: created, auth: auth, act: func(c control.AuthorityChange) {
					call := levelCall{
						level: int(c.Authority), trigger: trigger, start: start,
					}
					if c.Channel != nil {
						call.key = channel.Key(*c.Channel)
					}
					p.calls = append(p.calls, call)
					p.acted.Add(n.Key)
				},
			}
		}
		nodes[n.Key] = created
	}
	p.sched = MustSucceed(scheduler.New(prog.IR, nodes))
	return p
}

// open returns the factory of the nodes of p. Only a program with functions opens a
// WASM runtime.
func (p *levelProgram) open(
	ctx context.Context,
	auth *control.ProgramState,
) node.Factory {
	GinkgoHelper()
	var rt wazero.Runtime
	if len(p.prog.Functions) > 0 {
		rt = wazero.NewRuntime(ctx)
		DeferCleanup(rt.Close)
	}
	var (
		text      = stlstrings.NewProgramState()
		samples   = series.NewProgramState()
		channelsH = MustSucceed(channels.NewHost(ctx, rt, p.state, samples, text))
		statefulH = MustSucceed(stateful.NewHost(ctx, rt, samples, text))
		stringsH  = MustSucceed(stlstrings.NewHost(ctx, rt, text, nil))
		errorsH   = MustSucceed(stlerrors.NewHost(ctx, rt, nil))
	)
	MustSucceed(series.NewHost(ctx, rt, samples, text))
	p.time = MustSucceed(time.NewHost(
		ctx, rt, text, p.state, func(context.Context, string, string) {},
	))
	factory := node.CompoundFactory{
		channelsH,
		statefulH,
		p.time,
		selector.NewHost(),
		constant.NewHost(),
		variable.NewHost(),
		op.NewHost(),
		stable.NewHost(),
		control.NewHost(auth),
		MustSucceed(stlmath.NewHost(ctx, rt)),
	}
	if rt == nil {
		return factory
	}
	guest := MustSucceed(rt.Instantiate(ctx, p.prog.WASM))
	stringsH.SetMemory(guest.Memory())
	errorsH.SetMemory(guest.Memory())
	return node.CompoundFactory{factory, &wasm.Module{
		Module:        guest,
		Memory:        guest.Memory(),
		Strings:       text,
		Series:        samples,
		Channels:      p.state,
		NodeKeySetter: statefulH,
		BatchCapacity: wasm.DefaultBatchCapacity,
	}}
}

// scopesOf adds the path of the scope of each node at and under s to paths.
func scopesOf(s ir.Scope, path string, paths map[string]string) {
	path += "/" + s.Key
	add := func(members ir.Members) {
		for _, m := range members {
			if m.NodeKey != nil {
				paths[*m.NodeKey] = path
			}
			if m.Scope != nil {
				scopesOf(*m.Scope, path, paths)
			}
		}
	}
	for _, members := range s.Strata {
		add(members)
	}
	add(s.Steps)
}

// source tells what feeds the node with key.
func (p *levelProgram) source(key string) string {
	var parts []string
	for _, e := range p.prog.Edges {
		if e.Target.Node != key {
			continue
		}
		for _, n := range p.prog.Nodes {
			if n.Key == e.Source.Node {
				parts = append(parts, fmt.Sprint(
					e.Target.Param, e.Kind, n.Type, n.Inputs, n.Channels.Read,
					"(", p.source(n.Key), ")",
				))
			}
		}
	}
	slices.Sort(parts)
	return strings.Join(parts, ",")
}

// trigger returns what makes the call of the node key in scope, and whether the call
// acts with the start of its stage.
func (p *levelProgram) trigger(key, scope string) (trigger string, start bool) {
	source := p.source(key)
	if read, ok := p.reads(key); ok {
		return fmt.Sprintf("%s: channel %d", scope, read), source == ""
	}
	return scope + ": " + source, source == ""
}

// reads returns the channel whose samples alone make the call of the node key by ->, as
// they are or through an expression. Such calls act on one sample, so they do not meet
// now and then.
func (p *levelProgram) reads(key string) (read uint32, ok bool) {
	reads := make(set.Set[uint32])
	for {
		from := slices.IndexFunc(p.prog.Edges, func(e ir.Edge) bool {
			return e.Target.Node == key
		})
		if from < 0 {
			break
		}
		e := p.prog.Edges[from]
		if e.Kind != ir.EdgeKindContinuous {
			return 0, false
		}
		key = e.Source.Node
		n := p.prog.Nodes[slices.IndexFunc(p.prog.Nodes, func(n ir.Node) bool {
			return n.Key == key
		})]
		reads.Add(slices.Collect(maps.Keys(n.Channels.Read))...)
		if len(n.Channels.Read) == 0 && !strings.HasPrefix(n.Type, "expression_") {
			return 0, false
		}
	}
	if keys := reads.Slice(); len(keys) == 1 {
		return keys[0], true
	}
	return 0, false
}

// writes returns the channels that the program holds.
func (p *levelProgram) writes() set.Set[uint32] {
	keys := make(set.Set[uint32])
	for _, n := range p.prog.Nodes {
		for key := range n.Channels.Write {
			keys.Add(key)
		}
	}
	for key := range p.prog.Authorities.Channels {
		keys.Add(key)
	}
	return keys
}

// opens returns the level that the program opens key with.
func (p *levelProgram) opens(key channel.Key) int {
	if level, ok := p.prog.Authorities.Channels[uint32(key)]; ok {
		return int(level)
	}
	if p.prog.Authorities.Default != nil {
		return int(*p.prog.Authorities.Default)
	}
	return 255
}

// step executes one cycle with a sample of each channel in inputs, and returns the
// calls that acted in it.
func (p *levelProgram) step(
	ctx context.Context,
	inputs map[channel.Key]float64,
) []levelCall {
	var fr telem.Frame[uint32]
	for _, key := range slices.Sorted(maps.Keys(inputs)) {
		s := telem.NewSeriesFromAny(inputs[key], p.types[key])
		s.Alignment = p.next
		p.next++
		fr = fr.Append(uint32(key), s)
	}
	p.calls = nil
	p.state.Ingest(fr)
	// A minute ends each wait of the programs.
	p.at = p.at.Add(telem.Minute)
	p.time.SetNow(p.at)
	p.sched.Next(ctx, node.Cycle{
		Now:     p.at,
		Elapsed: telem.TimeSpan(p.at),
		Reason:  node.ReasonTimerTick,
	})
	p.state.ClearReads()
	return p.calls
}

// levelsBefore are the levels of a program on v0.62. A sample was stored only for a
// writer that held the data channel and its time channel, so the level on a data
// channel was the lower one. A command holds all the calls of a cycle. One that does
// not name the time channel gives it the highest level of its data channels, whichever
// channel the command names.
type levelsBefore struct {
	clock channel.Key
	time  int
	data  map[channel.Key]int
}

func (l *levelsBefore) apply(calls []levelCall) {
	if len(calls) == 0 {
		return
	}
	named := false
	for _, c := range calls {
		if c.key == 0 || c.key == l.clock {
			l.time, named = c.level, true
		}
		for key := range l.data {
			if c.key == 0 || c.key == key {
				l.data[key] = c.level
			}
		}
	}
	if !named && len(l.data) > 0 {
		l.time = slices.Max(slices.Collect(maps.Values(l.data)))
	}
}

func (l *levelsBefore) of(key channel.Key) int {
	return min(l.data[key], l.time)
}

// levelsAfter are the levels of a program after the upgrade.
type levelsAfter map[channel.Key]int

func (l levelsAfter) apply(calls []levelCall) {
	for _, c := range calls {
		for key := range l {
			if c.key == 0 || c.key == key {
				l[key] = c.level
			}
		}
	}
}

// meet reports whether a call for the time channel clock and a call for another channel
// act in one cycle by different triggers.
func meet(calls []levelCall, clock channel.Key) bool {
	return slices.ContainsFunc(calls, func(a levelCall) bool {
		return (a.key == clock || a.key == 0) &&
			slices.ContainsFunc(calls, func(b levelCall) bool {
				return b.key != clock && b.trigger != a.trigger &&
					(!a.start || !b.start) && (a.key != 0 || b.key != 0)
			})
	})
}

// levelMaker makes random programs that set levels.
type levelMaker struct {
	*rand.Rand
	users []retired.User
	// expressions is true to trigger some calls by an expression of a channel.
	expressions bool
}

func (m levelMaker) level() int {
	return []int{0, 20, 50, 100, 150, 200, 255}[m.IntN(7)]
}

// cluster returns the channels that the programs of m use.
func (m levelMaker) cluster() levelCluster {
	return levelCluster{
		before: levelNamesBefore,
		after:  levelNames,
		clocks: []levelClock{{key: daqTime, users: m.users}, ventClock},
	}
}

func quoted(path string) string {
	if strings.Contains(path, " ") {
		return "'" + path + "'"
	}
	return path
}

func (m levelMaker) call() string {
	target := ", channel="
	switch n := m.IntN(20); {
	case n < 7:
		target += "daq_time"
	case n < 13:
		target += quoted(m.users[m.IntN(len(m.users))].Path)
	case n < 15:
		target += "vent"
	case n < 16:
		target += "vent_time"
	case n < 18:
		target += "flag"
	default:
		target = ""
	}
	return fmt.Sprintf("control.set_authority(value=%d%s)\n", m.level(), target)
}

// levelExpressions are expressions of a trigger channel. The last two give no value for
// a sample of 0, so what they trigger does not act. Each is true for a sample of 2, so
// a call by => can act too.
var levelExpressions = []string{"u8(%s > 0)", "u8(10 / %s)", "u8(7 %% %s)"}

// calls returns calls that one trigger makes, or the start of their stage when stage is
// true.
func (m levelMaker) calls(indent string, stage bool) string {
	trigger := fmt.Sprintf("c_%d", m.IntN(3))
	if m.expressions && m.IntN(3) == 0 {
		trigger = fmt.Sprintf(levelExpressions[m.IntN(len(levelExpressions))], trigger)
	}
	// A sample of 0 does not pass the second one.
	if m.IntN(5) > 0 {
		trigger += " -> "
	} else {
		trigger += " => "
	}
	if stage && m.IntN(3) == 0 {
		trigger = ""
	}
	var b strings.Builder
	for range 1 + m.IntN(2) {
		b.WriteString(indent + trigger + m.call())
	}
	return b.String()
}

func (m levelMaker) block() string {
	switch m.IntN(5) {
	case 0:
		return ""
	case 1:
		return fmt.Sprintf("authority %d\n", m.level())
	}
	var entries []string
	if m.IntN(4) > 0 {
		entries = append(entries, strconv.Itoa(m.level()))
	}
	if m.IntN(2) == 0 {
		entries = append(entries, fmt.Sprintf("daq_time %d", m.level()))
	}
	if m.IntN(5) == 0 {
		entries = append(entries, fmt.Sprintf("vent_time %d", m.level()))
	}
	for _, u := range slices.Concat(m.users, ventClock.users) {
		if m.IntN(3) == 0 {
			entries = append(entries, fmt.Sprintf("%s %d", quoted(u.Path), m.level()))
		}
	}
	return "authority (" + strings.Join(entries, " ") + ")\n"
}

func (m levelMaker) program() string {
	var b strings.Builder
	b.WriteString("import control\n\n" + m.block())
	for _, u := range m.users {
		if m.IntN(5) > 0 {
			b.WriteString("trig -> " + quoted(u.Path) + "\n")
		}
	}
	if m.IntN(2) == 0 {
		b.WriteString("trig -> vent\n")
	}
	for range m.IntN(4) {
		b.WriteString(m.calls("", false))
	}
	switch m.IntN(4) {
	case 0, 1:
		return b.String()
	case 2:
		b.WriteString("sequence {\n")
	case 3:
		fmt.Fprintf(&b, "c_%d => main()\nsequence main() {\n", m.IntN(3))
	}
	last := m.IntN(3)
	for i := range last + 1 {
		// These calls are steps of the sequence.
		for range max(0, m.IntN(6)-3) {
			b.WriteString("    " + m.call())
		}
		b.WriteString("    stage {\n")
		for range m.IntN(3) {
			b.WriteString(m.calls("        ", true))
		}
		// The last stage has no next one, and v0.62.1 refuses a program that names it.
		if i < last {
			fmt.Fprintf(&b, "        c_%d => next\n", m.IntN(3))
		}
		b.WriteString("    }\n")
	}
	b.WriteString("}\n")
	return b.String()
}

// inputs returns the samples of the trigger channels of one cycle.
func (m levelMaker) inputs() map[channel.Key]float64 {
	in := make(map[channel.Key]float64)
	for range 1 + m.IntN(6)/5 {
		in[c0+channel.Key(m.IntN(3))] = float64(m.IntN(3))
	}
	return in
}

// convertLevels converts text for the cluster c as the upgrade does: only with the time
// channels that text names or that time a channel of retired.Held.
func convertLevels(
	ctx context.Context,
	text string,
	c levelCluster,
) retired.Result {
	GinkgoHelper()
	f := facts()
	f.Names = c.before
	f.Channels = make(map[channel.Key]retired.Channel, len(c.clocks))
	held := MustSucceed(retired.Held(ctx, program(text), f))
	for _, clock := range c.clocks {
		name := MustSucceed(c.before.ResolveKey(ctx, uint32(clock.key))).Name
		if !strings.Contains(text, name) &&
			!slices.ContainsFunc(clock.users, func(u retired.User) bool {
				return held.Contains(u.Key)
			}) {
			continue
		}
		f.Channels[clock.key] = retired.Channel{
			Key: clock.key, Path: name, Users: clock.users, Extra: name + "_extra",
		}
	}
	res := MustSucceed(retired.Convert(ctx, program(text), f))
	Expect(res.Parsed).To(BeTrue(), text)
	Expect(res.Extra).To(BeEmpty(), text)
	return res
}

// openLevels returns the levels on v0.62 that p opens the users of clock with.
func openLevels(p *levelProgram, clock levelClock) *levelsBefore {
	levels := &levelsBefore{
		clock: clock.key,
		time:  p.opens(clock.key),
		data:  make(map[channel.Key]int),
	}
	writes := p.writes()
	for _, u := range clock.users {
		if writes.Contains(uint32(u.Key)) {
			levels.data[u.Key] = p.opens(u.Key)
		}
	}
	return levels
}

// levelPair is a program before and after the upgrade, with its levels. It holds the
// levels of the data channels that the program holds: one that holds only a time
// channel stores no sample, so it is not checked.
type levelPair struct {
	old, converted *levelProgram
	was            []*levelsBefore
	is             levelsAfter
	// through is true to go on when calls of two triggers meet.
	through bool
	// started is true when one start made calls in two places.
	started bool
}

func openLevelPair(
	ctx context.Context,
	c levelCluster,
	before, after string,
) *levelPair {
	GinkgoHelper()
	p := &levelPair{
		old:       openLevelProgram(ctx, before, c.before),
		converted: openLevelProgram(ctx, after, c.after),
		is:        make(levelsAfter),
	}
	writes := p.converted.writes()
	for _, clock := range c.clocks {
		p.was = append(p.was, openLevels(p.old, clock))
		for _, u := range clock.users {
			if writes.Contains(uint32(u.Key)) {
				p.is[u.Key] = p.converted.opens(u.Key)
			}
		}
	}
	return p
}

// oneStart reports whether one start makes calls of calls in two places, such as a step
// and the stage after it.
func oneStart(calls []levelCall) bool {
	places := make(set.Set[string])
	for _, c := range calls {
		if c.start {
			places.Add(c.trigger)
		}
	}
	return len(places) > 1
}

// step executes one cycle of both programs. It reports whether a call acted in it, and
// whether calls that may change the levels met.
func (p *levelPair) step(
	ctx context.Context,
	inputs map[channel.Key]float64,
) (acted, met bool) {
	calls, later := p.old.step(ctx, inputs), p.converted.step(ctx, inputs)
	p.started = p.started || oneStart(calls)
	for _, levels := range p.was {
		if !p.through && meet(calls, levels.clock) {
			return true, true
		}
		levels.apply(calls)
	}
	p.is.apply(later)
	return len(calls) > 0, false
}

// difference tells the first channel that has another level, or "".
func (p *levelPair) difference() string {
	for _, levels := range p.was {
		for _, key := range slices.Sorted(maps.Keys(levels.data)) {
			if was := levels.of(key); p.is[key] != was {
				return fmt.Sprintf("channel %d had %d and has %d", key, was, p.is[key])
			}
		}
	}
	return ""
}

// levelDifference tells the first difference of the levels of two programs before any
// call acted, and the first one after it.
type levelDifference struct {
	before, after string
	// met is true when the programs ended because calls met.
	met bool
}

func (d levelDifference) String() string { return cmp.Or(d.before, d.after) }

// compare executes both programs with the samples that inputs gives.
func (p *levelPair) compare(
	ctx context.Context,
	inputs func() map[channel.Key]float64,
	cycles int,
) (d levelDifference) {
	if found := p.difference(); found != "" {
		d.before = "at the open: " + found
	}
	var (
		said  []string
		acted bool
	)
	for i := range cycles {
		var in map[channel.Key]float64
		if i > 0 {
			in = inputs()
		}
		calls, met := p.step(ctx, in)
		if met {
			d.met = true
			return d
		}
		acted = acted || calls
		said = append(said, fmt.Sprint(in))
		found := p.difference()
		if found == "" {
			continue
		}
		found = "after " + strings.Join(said, ", ") + ": " + found
		if acted {
			d.after = cmp.Or(d.after, found)
		} else {
			d.before = cmp.Or(d.before, found)
		}
	}
	return d
}

// levelCount is what the upgrade did to random programs.
type levelCount struct {
	// exact programs keep each level, and need no status.
	exact int
	// stopped programs do not compile, warned ones have another level, and needless
	// ones keep each level. All of them have a status.
	stopped, warned, needless []levelFault
	// warnedAfter counts the warned programs with another level after a call.
	warnedAfter int
	// silent programs have another level, or do not compile, with no status.
	silent []levelFault
	// needed counts the stopped programs that no text can keep, and idle are those
	// with a text that keeps each level. The other ones are not clear.
	needed int
	idle   []levelFault
	// crossed counts the stopped programs of form 1, freed those of case A, and both
	// those of the two. The spec saw no proof for the other ones.
	crossed, freed, both int
	// always counts the programs that go on with two triggers that always meet, and
	// alwaysDiffers are those with another level and no status.
	always        int
	alwaysDiffers []levelFault
	// started counts the programs that go on in which one start made calls in two
	// places.
	started int
	other   []levelFault
	// neither holds the shortest form of each program of other whose text has no shape
	// that the page of the user shows.
	neither []levelFault
	// met counts the orders of samples that ended because calls met.
	met int
}

// wrongLimit tells the first limit whose level is not the one that before opened its
// data channel with on v0.62, or "".
func wrongLimit(
	ctx context.Context,
	c levelCluster,
	before string,
	limits []retired.Limit,
) string {
	GinkgoHelper()
	p := openLevelProgram(ctx, before, c.before)
	for _, l := range limits {
		// The site of a limit with no level is a call.
		if l.Level < 0 {
			continue
		}
		for _, clock := range c.clocks {
			levels := openLevels(p, clock)
			if _, held := levels.data[l.User.Key]; !held {
				continue
			}
			if was := levels.of(l.User.Key); was != l.Level {
				return fmt.Sprintf(
					"a limit says %d for channel %d, which had %d",
					l.Level,
					l.User.Key,
					was,
				)
			}
		}
	}
	return ""
}

// stop counts the stopped program of fault.
func (n *levelCount) stop(fault levelFault, need needOfStop, forms stopForms) {
	n.stopped = append(n.stopped, fault)
	if need == needed {
		n.needed++
	}
	if need == needless {
		fault.note += ", a text with each level exists"
		n.idle = append(n.idle, fault)
	}
	switch {
	case forms.crossed && forms.freed:
		n.both++
	case forms.crossed:
		n.crossed++
	case forms.freed:
		n.freed++
	default:
		n.other = append(n.other, fault)
	}
}

// differs counts the program of fault when its levels differ after calls that always
// meet.
func (n *levelCount) differs(
	ctx context.Context,
	m levelMaker,
	c levelCluster,
	fault levelFault,
	orders, cycles int,
) {
	GinkgoHelper()
	for range orders {
		p := openLevelPair(ctx, c, fault.before, fault.after)
		p.through = true
		if d := p.compare(ctx, m.inputs, cycles); d.String() != "" {
			fault.note += ", " + d.String()
			n.alwaysDiffers = append(n.alwaysDiffers, fault)
			return
		}
	}
}

// wrongResult tells what is wrong with the stops and the limits of res, the conversion
// of before, or "".
func wrongResult(
	ctx context.Context,
	c levelCluster,
	before string,
	res retired.Result,
) string {
	GinkgoHelper()
	stopped := len(res.Stops) > 0
	// Each level that the upgrade cannot keep comes from a call.
	if (stopped || len(res.Limits) > 0) && !strings.Contains(before, "set_authority") {
		return "a stop or a limit with no call"
	}
	_, err := arc.CompileText(
		ctx,
		arc.Text{Raw: res.Program.Sources[0].Text},
		symtestutil.NewRoot(c.after),
	)
	switch {
	case err != nil && !stopped:
		return "does not compile and has no stop: " + err.Error()
	case err == nil && stopped:
		return "has a stop and compiles"
	}
	return wrongLimit(ctx, c, before, res.Limits)
}

// needOfStop tells whether a program that stops had to.
type needOfStop int

const (
	// unclear is for a program with a sequence, whose calls depend on the stage, and
	// for one with calls of two triggers that can meet.
	unclear needOfStop = iota
	needed
	needless
)

// stopNeed tells whether no text gives each data channel its level of v0.62 in each
// order of samples. In a text that does, a trigger always gives a data channel one
// level, or never changes it.
func stopNeed(ctx context.Context, c levelCluster, before string) needOfStop {
	GinkgoHelper()
	if strings.Contains(before, "sequence") {
		return unclear
	}
	p := openLevelProgram(ctx, before, c.before)
	p.step(ctx, nil)
	var triggers [][]levelCall
	for key := c0; key <= c2; key++ {
		acted := false
		// A call acts once, at the first sample that passes its trigger.
		for value := range 3 {
			calls := p.step(ctx, map[channel.Key]float64{key: float64(value)})
			if len(calls) == 0 {
				continue
			}
			if acted || slices.ContainsFunc(calls, func(a levelCall) bool {
				return a.trigger != calls[0].trigger
			}) {
				return unclear
			}
			acted = true
			triggers = append(triggers, calls)
		}
	}
	for _, clock := range c.clocks {
		if !openLevels(p, clock).exact(triggers) {
			return needed
		}
	}
	return needless
}

// exact reports whether each of triggers gives each data channel one level, or never
// changes it, in every order of triggers from l, with each trigger once.
func (l *levelsBefore) exact(triggers [][]levelCall) bool {
	effects := make(map[string]levelEffect)
	exact := true
	var play func(state *levelsBefore, acted int)
	play = func(state *levelsBefore, acted int) {
		for i, calls := range triggers {
			if acted&(1<<i) != 0 {
				continue
			}
			next := &levelsBefore{
				clock: l.clock, time: state.time, data: maps.Clone(state.data),
			}
			exact = !next.watch(effects, calls) && exact
			play(next, acted|1<<i)
		}
	}
	play(l, 0)
	return exact
}

// stopForms are the forms of the levels that no text keeps.
type stopForms struct {
	// crossed is true when a trigger that sets the time channel gave a data channel
	// two levels, by what came before (form 1).
	crossed bool
	// freed is true when a trigger that does not set the time channel did (case A).
	freed bool
}

// formsOf plays before in random orders of samples, and returns the forms that it saw.
// The same calls must always give one level, or never change it, in a text that keeps
// each level, so each form that it returns proves a need to stop.
func (m levelMaker) formsOf(
	ctx context.Context,
	c levelCluster,
	before string,
	orders int,
) (f stopForms) {
	GinkgoHelper()
	const cycles = 12
	effects := make(map[string]levelEffect)
	for range orders {
		p := openLevelProgram(ctx, before, c.before)
		was := make([]*levelsBefore, len(c.clocks))
		for i, clock := range c.clocks {
			was[i] = openLevels(p, clock)
		}
		for cycle := range cycles {
			in := make(map[channel.Key]float64)
			if cycle > 0 {
				in[c0+channel.Key(m.IntN(3))] = float64(m.IntN(2))
			}
			calls := p.step(ctx, in)
			if len(calls) == 0 {
				continue
			}
			for _, levels := range was {
				if !levels.watch(effects, calls) {
					continue
				}
				if slices.ContainsFunc(calls, func(c levelCall) bool {
					return c.key == 0 || c.key == levels.clock
				}) {
					f.crossed = true
				} else {
					f.freed = true
				}
			}
		}
		if f.crossed && f.freed {
			return f
		}
	}
	return f
}

// alwaysMeets reports whether before has two triggers whose calls meet, and never act
// without each other, in random orders of samples.
func (m levelMaker) alwaysMeets(
	ctx context.Context,
	c levelCluster,
	before string,
	orders int,
) bool {
	GinkgoHelper()
	const cycles = 12
	pairs := metPairs{
		met:   make(set.Set[[2]string]),
		alone: make(set.Set[[2]string]),
		seen:  make(set.Set[string]),
	}
	for range orders {
		p := openLevelProgram(ctx, before, c.before)
		pairs.add(c, p.step(ctx, nil))
		for range cycles - 1 {
			pairs.add(c, p.step(ctx, m.inputs()))
		}
	}
	return slices.ContainsFunc(slices.Collect(maps.Keys(pairs.met)), func(
		pair [2]string,
	) bool {
		return !pairs.alone.Contains(pair)
	})
}

// metPairs are pairs of triggers, by the cycles in which they acted.
type metPairs struct {
	// met are the pairs whose calls met in a cycle, and alone are the pairs of which
	// only one acted in a cycle.
	met, alone set.Set[[2]string]
	// seen are the triggers that acted.
	seen set.Set[string]
}

// add takes in the calls of one cycle.
func (p metPairs) add(c levelCluster, calls []levelCall) {
	acted := make(set.Set[string])
	for _, a := range calls {
		acted.Add(a.trigger)
		p.seen.Add(a.trigger)
		for _, b := range calls {
			if slices.ContainsFunc(c.clocks, func(clock levelClock) bool {
				return meet([]levelCall{a, b}, clock.key)
			}) {
				p.met.Add([2]string{a.trigger, b.trigger})
			}
		}
	}
	for a := range acted {
		for b := range p.seen {
			if !acted.Contains(b) {
				p.alone.Add([2]string{a, b}, [2]string{b, a})
			}
		}
	}
}

// levelEffect is what the same calls did to a data channel in all states so far.
type levelEffect struct {
	level int
	// set is true while they always gave level, and keep while they never changed it.
	set, keep bool
}

// watch applies calls to l and joins what they did to effects. It reports whether they
// neither always give a data channel one level nor never change it.
func (l *levelsBefore) watch(effects map[string]levelEffect, calls []levelCall) bool {
	before := make(map[channel.Key]int, len(l.data))
	for key := range l.data {
		before[key] = l.of(key)
	}
	l.apply(calls)
	crossed := false
	for key, was := range before {
		id, level := fmt.Sprint(key, " ", calls), l.of(key)
		e, ok := effects[id]
		if !ok {
			e = levelEffect{level: level, set: true, keep: true}
		}
		e.set = e.set && e.level == level
		e.keep = e.keep && was == level
		effects[id] = e
		crossed = crossed || !e.set && !e.keep
	}
	return crossed
}

// play compares the two programs of fault in orders orders of samples. It returns the
// first differences, and whether one start made calls in two places.
func (n *levelCount) play(
	ctx context.Context,
	m levelMaker,
	c levelCluster,
	fault levelFault,
	orders, cycles int,
) (all levelDifference, started bool) {
	GinkgoHelper()
	for range orders {
		p := openLevelPair(ctx, c, fault.before, fault.after)
		d := p.compare(ctx, m.inputs, cycles)
		started = started || p.started
		all.before = cmp.Or(all.before, d.before)
		all.after = cmp.Or(all.after, d.after)
		if d.met {
			n.met++
		}
	}
	return all, started
}

// add converts before and compares its levels in orders of samples.
func (n *levelCount) add(
	ctx context.Context,
	m levelMaker,
	before string,
	orders, cycles int,
) {
	GinkgoHelper()
	var (
		c     = m.cluster()
		res   = convertLevels(ctx, before, c)
		fault = levelFault{
			before: before,
			after:  res.Program.Sources[0].Text,
			note:   fmt.Sprintf("%d users", len(m.users)),
		}
		limited = len(res.Limits) > 0
	)
	silent := func(note string) {
		fault.note += ", " + note
		n.silent = append(n.silent, fault)
	}
	if note := wrongResult(ctx, c, before, res); note != "" {
		silent(note)
		return
	}
	if len(res.Stops) > 0 {
		forms := m.formsOf(ctx, c, before, 60)
		n.stop(fault, stopNeed(ctx, c, before), forms)
		if forms == (stopForms{}) && shapeOf(before) == shapeNeither {
			n.neither = append(n.neither, m.shorten(ctx, c, fault))
		}
		return
	}
	always := m.alwaysMeets(ctx, c, before, 60)
	if always {
		n.always++
	}
	all, started := n.play(ctx, m, c, fault, orders, cycles)
	if started {
		n.started++
		fault.note += ", one start in two places"
	}
	if always && !limited && all.String() == "" {
		n.differs(ctx, m, c, fault, orders, cycles)
	}
	fault.note += ", " + all.String()
	switch {
	case all.String() == "" && limited:
		n.needless = append(n.needless, fault)
	case all.String() == "":
		n.exact++
	case !limited:
		n.silent = append(n.silent, fault)
	default:
		n.warned = append(n.warned, fault)
		if all.after != "" {
			n.warnedAfter++
		}
	}
}

// totals returns how many programs have each verdict of verdictOf.
func (n *levelCount) totals() [6]int {
	return [...]int{
		len(n.alwaysDiffers), len(n.silent), len(n.stopped), len(n.warned),
		len(n.needless), n.exact,
	}
}

// verdictOf returns a letter for the program that changed the totals: d when calls that
// always meet differ, x for silent, s for stopped, w for warned, n for needless, and e
// for exact.
func verdictOf(was, is [6]int) byte {
	for i := range was {
		if is[i] > was[i] {
			return "dxswne"[i]
		}
	}
	return '?'
}

func (n *levelCount) String() string {
	return fmt.Sprintf(
		"exact %d stopped %d form-1 %d case-A %d both %d other %d needed %d idle %d "+
			"started %d always %d always-differs %d warned-before %d "+
			"warned-after %d needless %d silent %d met %d",
		n.exact,
		len(n.stopped),
		n.crossed,
		n.freed,
		n.both,
		len(n.other),
		n.needed,
		len(n.idle),
		n.started,
		n.always,
		len(n.alwaysDiffers),
		len(n.warned)-n.warnedAfter,
		n.warnedAfter,
		len(n.needless),
		len(n.silent),
		n.met,
	)
}

// importCount is what the upgrade said about programs that import the module of a user.
// A call in the module could raise a level that the time channel held down.
type importCount struct {
	// told counts the levels held down that a status names, and free the programs with
	// none.
	told, free int
	silent     []levelFault
}

// add converts before with an import of a user's module.
func (n *importCount) add(ctx context.Context, c levelCluster, before string) {
	GinkgoHelper()
	p := openLevelProgram(ctx, before, c.before)
	text := strings.Replace(
		before, "import control\n", "import control\nimport rig.valves\n", 1,
	)
	res := convertLevels(ctx, text, c)
	free := true
	for _, clock := range c.clocks {
		levels := openLevels(p, clock)
		for key, own := range levels.data {
			if own <= levels.time {
				continue
			}
			free = false
			if len(res.Stops) > 0 || slices.ContainsFunc(
				res.Limits, func(l retired.Limit) bool { return l.User.Key == key },
			) {
				n.told++
				continue
			}
			n.silent = append(n.silent, levelFault{
				before: text,
				after:  res.Program.Sources[0].Text,
				note:   fmt.Sprintf("no word of the level %d of channel %d", own, key),
			})
		}
	}
	if free {
		n.free++
	}
}

// levelFault is a program whose levels the upgrade changes.
type levelFault struct{ before, after, note string }

// levelShape is a shape of the text of a stopped program.
type levelShape int

const (
	// shapeNeither has none of the others.
	shapeNeither levelShape = iota
	// shapeArrows has a source with a line by => and one by ->.
	shapeArrows
	// shapeStart has a call with no trigger, at the start of a stage or as a step.
	shapeStart
)

// shapeOf returns the first shape that text has.
func shapeOf(text string) levelShape {
	arrows, start := make(map[string]string), false
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		start = start || strings.HasPrefix(line, "control.set_authority(")
		for _, arrow := range []string{" => ", " -> "} {
			source, _, ok := strings.Cut(line, arrow)
			if !ok {
				continue
			}
			if other, seen := arrows[source]; seen && other != arrow {
				return shapeArrows
			}
			arrows[source] = arrow
		}
	}
	if start {
		return shapeStart
	}
	return shapeNeither
}

// shapes counts faults by shape.
func shapes(faults []levelFault) string {
	var n [3]int
	for _, f := range faults {
		n[shapeOf(f.before)]++
	}
	return fmt.Sprintf(
		"arrows %d start %d neither %d", n[shapeArrows], n[shapeStart], n[shapeNeither],
	)
}

// shorten takes lines and blocks out of the program of fault while it still stops with
// neither form 1 nor case A.
func (m levelMaker) shorten(
	ctx context.Context,
	c levelCluster,
	fault levelFault,
) levelFault {
	GinkgoHelper()
	lines := strings.SplitAfter(fault.before, "\n")
	for i := 0; i < len(lines); {
		// A time channel with no data beside it would go to another channel.
		if strings.HasPrefix(lines[i], "trig -> ") {
			i++
			continue
		}
		less := slices.Delete(slices.Clone(lines), i, blockEnd(lines, i))
		text := strings.Join(less, "")
		if _, err := arc.CompileText(
			ctx, arc.Text{Raw: text}, symtestutil.NewRoot(c.before),
		); err != nil {
			i++
			continue
		}
		res := convertLevels(ctx, text, c)
		if len(res.Stops) == 0 || m.formsOf(ctx, c, text, 60) != (stopForms{}) {
			i++
			continue
		}
		// A line that had to stay before can go now.
		lines, i = less, 0
		fault.before, fault.after = text, res.Program.Sources[0].Text
	}
	return fault
}

// blockEnd returns the end of the line i of lines, or of the block that it opens.
func blockEnd(lines []string, i int) int {
	depth := 0
	for j := i; j < len(lines); j++ {
		depth += strings.Count(lines[j], "{") - strings.Count(lines[j], "}")
		if depth <= 0 {
			return j + 1
		}
	}
	return len(lines)
}

// digits matches the numbers of a program, which its shape leaves out.
var digits = regexp.MustCompile(`\d+`)

// shortest returns the n shortest faults of different shapes.
func shortest(faults []levelFault, n int) string {
	slices.SortFunc(faults, func(a, b levelFault) int {
		return cmp.Or(
			cmp.Compare(len(a.before), len(b.before)), cmp.Compare(a.before, b.before),
		)
	})
	var (
		out    strings.Builder
		shapes = make(set.Set[string])
	)
	for _, f := range faults {
		shape := digits.ReplaceAllString(f.before, "0")
		if shapes.Contains(shape) || len(shapes) == n {
			continue
		}
		shapes.Add(shape)
		fmt.Fprintf(&out, "---- %s\n%s==== after\n%s", f.note, f.before, f.after)
	}
	return out.String()
}

var _ = Describe("Check: the levels of a program before and after the upgrade", func() {
	const head = "import control\n\n"
	// The other writer of these forms held 100, so the program stored its samples when
	// its level was higher.
	DescribeTable(
		"Should model the levels that v0.62.1 gave the forms it executed",
		func(ctx SpecContext, text string, before, after [2]bool) {
			p := openLevelProgram(
				ctx, head+text+"\ntrig -> ai_0\ntrig -> 'rig.ai 1'\n", levelNamesBefore,
			)
			levels := openLevels(p, levelClock{key: daqTime, users: levelUsers[:2]})
			stores := func() [2]bool {
				return [2]bool{levels.of(ai0) > 100, levels.of(ai1) > 100}
			}
			levels.apply(p.step(ctx, nil))
			Expect(stores()).To(Equal(before))
			levels.apply(p.step(ctx, map[channel.Key]float64{c0: 1}))
			Expect(stores()).To(Equal(after))
		},
		Entry(
			"no call at 200",
			"authority 200",
			[2]bool{true, true},
			[2]bool{true, true},
		),
		Entry("no call at 50", "authority 50", [2]bool{}, [2]bool{}),
		Entry("the time down", "authority 200\n"+
			"c_0 -> control.set_authority(value=50, channel=daq_time)",
			[2]bool{true, true}, [2]bool{}),
		Entry("the time up", "authority 50\n"+
			"c_0 -> control.set_authority(value=200, channel=daq_time)",
			[2]bool{}, [2]bool{}),
		Entry("each channel down", "authority 200\n"+
			"c_0 -> control.set_authority(value=50, channel=daq_time)\n"+
			"c_0 -> control.set_authority(value=50, channel=ai_0)\n"+
			"c_0 -> control.set_authority(value=50, channel='rig.ai 1')",
			[2]bool{true, true}, [2]bool{}),
		Entry("each channel up", "authority 50\n"+
			"c_0 -> control.set_authority(value=200, channel=daq_time)\n"+
			"c_0 -> control.set_authority(value=200, channel=ai_0)\n"+
			"c_0 -> control.set_authority(value=200, channel='rig.ai 1')",
			[2]bool{}, [2]bool{true, true}),
		Entry("the time and one data channel down", "authority 200\n"+
			"c_0 -> control.set_authority(value=50, channel=daq_time)\n"+
			"c_0 -> control.set_authority(value=50, channel=ai_0)",
			[2]bool{true, true}, [2]bool{}),
		Entry("the time and one data channel up", "authority 50\n"+
			"c_0 -> control.set_authority(value=200, channel=daq_time)\n"+
			"c_0 -> control.set_authority(value=200, channel=ai_0)",
			[2]bool{}, [2]bool{true, false}),
		Entry("one data channel down", "authority 200\n"+
			"c_0 -> control.set_authority(value=50, channel=ai_0)",
			[2]bool{true, true}, [2]bool{false, true}),
		Entry("one data channel up", "authority 50\n"+
			"c_0 -> control.set_authority(value=200, channel=ai_0)",
			[2]bool{}, [2]bool{true, false}),
		Entry("a low entry of the time", "authority (200 daq_time 50)",
			[2]bool{}, [2]bool{}),
		Entry("a high entry of the time", "authority (50 daq_time 200)",
			[2]bool{}, [2]bool{}),
		Entry("a low entry of the time, then a data channel to 200",
			"authority (200 daq_time 50)\n"+
				"c_0 -> control.set_authority(value=200, channel=ai_0)",
			[2]bool{}, [2]bool{true, true}),
		Entry("a low entry of the time, then a data channel to 150",
			"authority (200 daq_time 50)\n"+
				"c_0 -> control.set_authority(value=150, channel=ai_0)",
			[2]bool{}, [2]bool{true, true}),
		Entry("a low entry of the time, then a data channel to 60",
			"authority (200 daq_time 50 'rig.ai 1' 60)\n"+
				"c_0 -> control.set_authority(value=60, channel=ai_0)",
			[2]bool{}, [2]bool{}),
		Entry("a high entry of one data channel", "authority (50 ai_0 200)",
			[2]bool{}, [2]bool{}),
		Entry("a low entry of the time, then a call for another channel",
			"authority (200 daq_time 50)\n"+
				"c_0 -> control.set_authority(value=150, channel=vent)",
			[2]bool{}, [2]bool{true, true}),
		Entry("a low entry of the time, then a call for a virtual channel",
			"authority (200 daq_time 50)\n"+
				"c_0 -> control.set_authority(value=150, channel=flag)",
			[2]bool{}, [2]bool{true, true}),
		Entry("a low entry of the time, then a call for another time channel",
			"authority (200 daq_time 50)\n"+
				"c_0 -> control.set_authority(value=150, channel=vent_time)",
			[2]bool{}, [2]bool{true, true}),
		Entry("the time down and a data channel up in one cycle",
			"authority 200\n"+
				"c_0 => control.set_authority(value=200, channel=ai_0)\n"+
				"c_0 -> control.set_authority(value=50, channel=daq_time)",
			[2]bool{true, true}, [2]bool{}),
	)

	// One start makes the calls of a step and of the stage after it, so they act in one
	// cycle each time.
	DescribeTable("Should keep a level that one start sets in two places",
		func(ctx SpecContext, text string, stops bool) {
			var (
				m     = levelMaker{users: levelUsers[:1]}
				c     = m.cluster()
				res   = convertLevels(ctx, head+text, c)
				after = res.Program.Sources[0].Text
			)
			if stops && len(res.Stops) > 0 {
				return
			}
			Expect(res.Stops).To(BeEmpty())
			for _, order := range [][]channel.Key{{c0, c1, c2}, {c2, c0, c1}} {
				p := openLevelPair(ctx, c, head+text, after)
				_, met := p.step(ctx, nil)
				Expect(met).To(BeFalse())
				Expect(p.difference()).To(BeEmpty(), after)
				for _, key := range order {
					_, met = p.step(ctx, map[channel.Key]float64{key: 1})
					Expect(met).To(BeFalse())
					Expect(p.difference()).To(BeEmpty(), after)
				}
			}
		},
		Entry("the time, then the data", `trig -> ai_0
sequence {
    control.set_authority(value=100, channel=daq_time)
    stage {
        control.set_authority(value=150, channel=ai_0)
    }
}
`, false),
		Entry("the data, then the time", `trig -> ai_0
sequence {
    control.set_authority(value=150, channel=ai_0)
    stage {
        control.set_authority(value=100, channel=daq_time)
    }
}
`, false),
		Entry("the time, then another channel", `authority 200
trig -> ai_0
sequence {
    control.set_authority(value=100, channel=daq_time)
    stage {
        control.set_authority(value=20, channel=flag)
    }
}
`, false),
		Entry("between two stages", `trig -> ai_0
sequence {
    stage {
        c_0 => next
    }
    control.set_authority(value=100, channel=daq_time)
    stage {
        control.set_authority(value=150, channel=ai_0)
    }
}
`, false),
		// Another stage can start this stage with no step before it, so the level after
		// its start is 100 or 150.
		Entry("before a stage that another stage names", `trig -> ai_0
sequence {
    control.set_authority(value=100, channel=daq_time)
    stage first {
        control.set_authority(value=150, channel=ai_0)
        c_1 => next
    }
    stage second {
        c_2 => first
    }
}
`, true),
	)

	const sequences = 16
	entries := make([]TableEntry, 0, sequences)
	for sequence := range uint64(sequences) {
		entries = append(entries, Entry(fmt.Sprintf("sequence %d", sequence), sequence))
	}
	// A level may differ with no status only when calls for the time and for its data
	// meet in one cycle by different triggers.
	check := func(
		ctx context.Context,
		sequence, programs uint64,
		expressions bool,
	) (exact int) {
		GinkgoHelper()
		const orders, cycles = 6, 8
		// The unnamed programs name no time channel.
		var (
			named, unnamed  levelCount
			imports         importCount
			verdicts, texts strings.Builder
		)
		for i := range programs {
			m := levelMaker{
				Rand: rand.New(rand.NewPCG(sequence, i)), expressions: expressions,
			}
			m.users = levelUsers[:1+m.IntN(len(levelUsers))]
			text, n := m.program(), &unnamed
			if strings.Contains(text, "daq_time") ||
				strings.Contains(text, "vent_time") {
				n = &named
			}
			was := n.totals()
			n.add(ctx, m, text, orders, cycles)
			verdict := verdictOf(was, n.totals())
			verdicts.WriteByte(verdict)
			if expressions {
				fmt.Fprintf(&texts, "PROGRAM %d/%d %c\n%s", sequence, i, verdict, text)
			}
			imports.add(ctx, m.cluster(), text)
		}
		AddReportEntry("the programs", fmt.Sprintf(
			"COUNT named %s\nCOUNT unnamed %s\n"+
				"COUNT imports told %d free %d silent %d\n"+
				"VERDICTS %d/%t %s\n%sSHAPES of the other stops: %s\nNEITHER\n%s"+
				"STOPPED\n%sOTHER\n%sALWAYS\n%sWARNED\n%sNEEDLESS\n%sEND",
			&named, &unnamed, imports.told, imports.free, len(imports.silent),
			sequence, expressions, verdicts.String(), texts.String(),
			shapes(slices.Concat(named.other, unnamed.other)),
			shortest(slices.Concat(named.neither, unnamed.neither), 1000),
			shortest(slices.Concat(named.stopped, unnamed.stopped), 4),
			shortest(slices.Concat(named.other, unnamed.other), 4),
			shortest(slices.Concat(named.alwaysDiffers, unnamed.alwaysDiffers), 4),
			shortest(slices.Concat(named.warned, unnamed.warned), 4),
			shortest(slices.Concat(named.needless, unnamed.needless), 4),
		))
		silent := slices.Concat(
			named.silent, unnamed.silent, imports.silent, named.idle, unnamed.idle,
		)
		if len(silent) > 0 {
			Fail(fmt.Sprintf(
				"%d programs are wrong in silence or stop with no need, the shortest are\n%s",
				len(silent),
				shortest(silent, 8),
			))
		}
		return named.exact + unnamed.exact
	}
	DescribeTable("Should keep the level of each data channel",
		func(ctx SpecContext, sequence uint64) {
			// The full sweep checks these programs and more.
			programs := uint64(Sweep(50, 250))
			Expect(check(ctx, sequence, programs, false)).
				To(BeNumerically(">", programs/4))
		},
		entries,
	)
	DescribeTable("Should keep the level when expressions make calls",
		func(ctx SpecContext, sequence uint64) {
			// Each program holds many runtimes until the end of its spec.
			programs := uint64(Sweep(8, 20))
			Expect(check(ctx, sequence, programs, true)).To(BeNumerically(">", 0))
		},
		entries,
	)

	// Measured on v0.62.1.
	It("Should give a failed call its level at a later sample", func(ctx SpecContext) {
		c := levelMaker{users: levelUsers[:1]}.cluster()
		play := func(samples ...float64) (got []int) {
			GinkgoHelper()
			p := openLevelProgram(ctx, head+`trig -> ai_0
c_0 -> control.set_authority(value=50, channel=daq_time)
u8(10 / c_0) -> control.set_authority(value=200, channel=ai_0)
`, c.before)
			levels := openLevels(p, c.clocks[0])
			levels.apply(p.step(ctx, nil))
			for _, sample := range samples {
				levels.apply(p.step(ctx, map[channel.Key]float64{c0: sample}))
				got = append(got, levels.of(ai0))
			}
			return got
		}
		Expect(play(0, 2)).To(Equal([]int{50, 200}))
		Expect(play(2, 0)).To(Equal([]int{50, 50}))
	})

	// A line whose expression gives no value for a sample does not act, and the other
	// line of the channel does. A call acts once, so the failed one can act later and
	// alone. v0.62.1 gave 50 and then 200 to the samples 0 and 2, and 50 to the sample
	// 2.
	DescribeTable("Should keep the level when one of two calls does not act",
		func(ctx SpecContext, byTime, byData string, stops bool) {
			c := levelMaker{users: levelUsers[:1]}.cluster()
			text := fmt.Sprintf(
				"%strig -> ai_0\n%s -> control.set_authority(value=50, channel=daq_time)\n"+
					"%s -> control.set_authority(value=200, channel=ai_0)\n",
				head,
				byTime,
				byData,
			)
			res := convertLevels(ctx, text, c)
			after := res.Program.Sources[0].Text
			AddReportEntry("the upgrade", fmt.Sprintf(
				"TRAP %s, %s: %d stops, %d limits\n%sEND",
				byTime, byData, len(res.Stops), len(res.Limits), after,
			))
			stopped := len(res.Stops) > 0
			for _, samples := range [][]float64{{0, 1, 0}, {1, 0, 1}, {2, 0, 2}} {
				if stopped {
					break
				}
				p := openLevelPair(ctx, c, text, after)
				p.through = true
				i := -1
				d := p.compare(ctx, func() map[channel.Key]float64 {
					i++
					return map[channel.Key]float64{c0: samples[i]}
				}, len(samples)+1)
				Expect(d.String()).To(BeEmpty(), after)
			}
			Expect(stopped).To(Equal(stops), after)
		},
		Entry("a comparison, which always gives one", "c_0", "u8(c_0 > 0)", false),
		Entry("the data by a division", "c_0", "u8(10 / c_0)", true),
		Entry("the time by a division", "u8(10 / c_0)", "c_0", false),
		Entry("the data by a modulo", "c_0", "u8(10 % c_0)", true),
		Entry("a comparison and a division", "u8(c_0 > 0)", "u8(10 / c_0)", true),
		Entry("both by one division", "u8(10 / c_0)", "u8(10 / c_0)", false),
	)
})
