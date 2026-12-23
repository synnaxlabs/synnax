// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package retired_test

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"math/rand/v2"
	"regexp"
	"slices"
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
		dt := MustBeOk(sym.Type.Unwrap().ToTelem())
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
			trigger := scopes[n.Key] + ": " + p.source(n.Key)
			p.setters.Add(n.Key)
			created = levelNode{
				Node: created, auth: auth, act: func(c control.AuthorityChange) {
					call := levelCall{level: int(c.Authority), trigger: trigger}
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
		channelsH = MustSucceed(channels.NewHost(ctx, rt, p.state, text))
		statefulH = MustSucceed(stateful.NewHost(ctx, rt, samples, text))
		stringsH  = MustSucceed(stlstrings.NewHost(ctx, rt, text, nil))
		errorsH   = MustSucceed(stlerrors.NewHost(ctx, rt, nil))
	)
	MustSucceed(series.NewHost(ctx, rt, samples))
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
	return append(factory, &wasm.Module{
		Module:        guest,
		Memory:        guest.Memory(),
		Strings:       text,
		Channels:      p.state,
		NodeKeySetter: statefulH,
		BatchCapacity: wasm.DefaultBatchCapacity,
	})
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
					(a.key != 0 || b.key != 0)
			})
	})
}

// levelMaker makes random programs that set levels.
type levelMaker struct {
	*rand.Rand
	users []retired.User
}

func (m levelMaker) level() int {
	return []int{0, 20, 50, 100, 150, 200, 255}[m.IntN(7)]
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

// calls returns calls that one trigger makes, or the start of their stage when stage is
// true.
func (m levelMaker) calls(indent string, stage bool) string {
	trigger := fmt.Sprintf("c_%d", m.IntN(3))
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
		entries = append(entries, fmt.Sprint(m.level()))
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
	for range 1 + m.IntN(3) {
		// These calls are steps of the sequence.
		for range max(0, m.IntN(6)-3) {
			b.WriteString("    " + m.call())
		}
		b.WriteString("    stage {\n")
		for range m.IntN(3) {
			b.WriteString(m.calls("        ", true))
		}
		fmt.Fprintf(&b, "        c_%d => next\n    }\n", m.IntN(3))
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

// convertLevels converts text for the cluster c.
func convertLevels(
	ctx context.Context,
	text string,
	c levelCluster,
) retired.Result {
	GinkgoHelper()
	f := facts()
	f.Names = c.before
	f.Channels = make(map[channel.Key]retired.Channel, len(c.clocks))
	for _, clock := range c.clocks {
		name := MustSucceed(c.before.ResolveKey(ctx, uint32(clock.key))).Name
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

// step executes one cycle of both programs. It reports false when calls that may
// change the levels meet in it.
func (p *levelPair) step(ctx context.Context, inputs map[channel.Key]float64) bool {
	calls, later := p.old.step(ctx, inputs), p.converted.step(ctx, inputs)
	for _, levels := range p.was {
		if meet(calls, levels.clock) {
			return false
		}
		levels.apply(calls)
	}
	p.is.apply(later)
	return true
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

// compare executes both programs with the samples that inputs gives. It tells the first
// difference, or "", and whether it ended because calls met.
func (p *levelPair) compare(
	ctx context.Context,
	inputs func() map[channel.Key]float64,
	cycles int,
) (difference string, met bool) {
	if d := p.difference(); d != "" {
		return "at the open: " + d, false
	}
	var said []string
	for i := range cycles {
		var in map[channel.Key]float64
		if i > 0 {
			in = inputs()
		}
		if !p.step(ctx, in) {
			return "", true
		}
		said = append(said, fmt.Sprint(in))
		if d := p.difference(); d != "" {
			return "after " + strings.Join(said, ", ") + ": " + d, false
		}
	}
	return "", false
}

// levelFault is a program whose levels the upgrade changes.
type levelFault struct{ before, after, note string }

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

	const sequences = 16
	entries := make([]TableEntry, 0, sequences)
	for sequence := range uint64(sequences) {
		entries = append(entries, Entry(fmt.Sprintf("sequence %d", sequence), sequence))
	}
	// Two results may differ: a program with calls that the upgrade stops, and one
	// where
	// calls for the time and for its data meet in one cycle by different triggers.
	DescribeTable("Should keep the level of each data channel",
		func(ctx SpecContext, sequence uint64) {
			const programs, orders, cycles = 250, 6, 8
			var (
				faults, stops []levelFault
				kept, met     int
			)
			for i := range uint64(programs) {
				m := levelMaker{Rand: rand.New(rand.NewPCG(sequence, i))}
				m.users = levelUsers[:1+m.IntN(len(levelUsers))]
				before := m.program()
				c := levelCluster{
					before: levelNamesBefore,
					after:  levelNames,
					clocks: []levelClock{{key: daqTime, users: m.users}, ventClock},
				}
				res := convertLevels(ctx, before, c)
				after := res.Program.Sources[0].Text
				if len(res.Stops) > 0 {
					stop := levelFault{
						before: before, note: fmt.Sprintf("%d users", len(m.users)),
					}
					stops = append(stops, stop)
					// Each level that the upgrade cannot keep comes from a call.
					if !strings.Contains(before, "set_authority") {
						stop.after, stop.note = after, stop.note+", stopped with no call"
						faults = append(faults, stop)
					}
					continue
				}
				kept++
				for range orders {
					note, ended := openLevelPair(ctx, c, before, after).compare(
						ctx, m.inputs, cycles,
					)
					if ended {
						met++
					}
					if note != "" {
						faults = append(faults, levelFault{
							before: before, after: after,
							note: fmt.Sprintf("%d users, %s", len(m.users), note),
						})
						break
					}
				}
			}
			AddReportEntry("the programs", fmt.Sprintf(
				"%d converted, %d stopped, %d orders where calls met\n%s",
				kept, len(stops), met, shortest(stops, 8),
			))
			Expect(kept).To(BeNumerically(">", programs/4))
			if len(faults) > 0 {
				Fail(fmt.Sprintf(
					"%d programs have other levels or stop with no call, beside %d converted "+
						"ones, the shortest are\n%s",
					len(faults),
					kept,
					shortest(faults, 8),
				))
			}
		},
		entries,
	)
})
