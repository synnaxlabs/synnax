// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package retired

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/antlr4-go/antlr/v4"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/set"
)

// In v0.62, a sample of a data channel was stored only when its writer held both the
// data channel and its time channel, so the level of an Arc on a data channel was the
// lower one of its two levels. A call that set the level of any channel, with none for
// the time channel beside it, also set the level of the time channel to the highest of
// its data channels, so the time channel did not limit them any more. The last one of
// the calls in one cycle gave the level. The calls of one trigger act in one cycle, and
// calls with different triggers are taken as if each acted in a cycle of its own.

// setAuthority is the name of the function that sets a level.
const setAuthority = "set_authority"

// absolute is the level of a channel that nothing sets.
const absolute = 255

// levels are the levels that a value can have, from lo to hi.
type levels struct{ lo, hi int }

// levelOf returns the levels of a value with the given text, which are all of them for
// a value that is not a number.
func levelOf(text string) levels {
	if v, err := strconv.ParseUint(text, 10, 8); err == nil {
		return levels{lo: int(v), hi: int(v)}
	}
	return levels{hi: absolute}
}

func (l levels) constant() bool { return l.lo == l.hi }

// entry is the entry of a channel in an authority block.
type entry struct {
	site  site
	level int
	// start and end are the runes of the number.
	start, end int
}

// call is a call of set_authority, in a text or as a graph node.
type call struct {
	// key is the channel whose level the call sets, or 0 for every channel.
	key channel.Key
	// value is the text of the level, and level what it can be.
	value string
	level levels
	// triggers tell what makes the call. Two calls with one trigger act together. A
	// call at the start of a stage has one for each way to start the stage.
	triggers []string
	// source is the index of the text of the call, or -1 for the graph node.
	source int
	node   string
	site   site
	// valueStart and valueEnd are the runes of the level.
	valueStart, valueEnd int
	// start and end are the runes of the flow that ends in the call, or of a call that
	// is an item of a stage or a sequence. sourceEnd is the end of the node before the
	// call. For an entry of a routing table, start and sourceEnd are the start of the
	// entry.
	start, sourceEnd, end int
	// begin is the start of the call itself.
	begin int
	// calls is true when the flow calls another function before the call.
	calls bool
	// waits is true when the flow is a step that waits for a value.
	waits bool
	// late is true when the call acts after those of its moment that are not late.
	late bool
	// fails is the text of the expression before the call when it can give no value for
	// a sample, so the call can act later than the others of its trigger.
	fails string
}

// copies reports whether the program can make another call beside c. A copy of its flow
// calls the functions of the flow twice, and a step that follows c needs no flow.
func (c call) copies() bool {
	return c.source < 0 || (c.end > 0 && (!c.calls || c.waits))
}

// authority is what a program sets the levels of its channels to.
type authority struct {
	// def is the level of each channel with no entry.
	def     int
	entries map[channel.Key]entry
	calls   []call
}

// base returns the level of k before any call.
func (a authority) base(k channel.Key) int {
	if e, ok := a.entries[k]; ok {
		return e.level
	}
	return a.def
}

// sets reports whether a names k, so the program holds the channel.
func (a authority) sets(k channel.Key) bool {
	_, ok := a.entries[k]
	return ok || slices.ContainsFunc(a.calls, func(c call) bool { return c.key == k })
}

// node returns the index in a.calls of the set_authority node of key.
func (a authority) node(key string) int {
	return slices.IndexFunc(a.calls, func(c call) bool {
		return c.source < 0 && c.node == key
	})
}

// maxParts is the most parts of one trigger that can act apart.
const maxParts = 8

// moments returns the indices of the calls that can act together, or false when there
// are too many. A call acts once, at the first value that it gets. So the calls behind
// an expression that can fail can act later than the others of their trigger, and there
// is a moment for each set of such parts.
func (a authority) moments() ([][]int, bool) {
	var out [][]int
	for _, together := range a.triggered() {
		part := func(i, _ int) string { return a.calls[i].fails }
		parts := lo.Uniq(lo.Map(together, part))
		if len(parts) > maxParts {
			return nil, false
		}
		for left := range 1<<len(parts) - 1 {
			out = append(out, lo.Filter(together, func(i, _ int) bool {
				return left&(1<<slices.Index(parts, part(i, 0))) == 0
			}))
		}
	}
	return out, true
}

// triggered returns the indices of the calls of each trigger.
func (a authority) triggered() [][]int {
	var out [][]int
	at := make(map[string]int)
	for i, c := range a.calls {
		for _, trigger := range c.triggers {
			m, ok := at[trigger]
			if !ok || trigger == "" {
				m = len(out)
				at[trigger] = m
				out = append(out, nil)
			}
			out[m] = append(out[m], i)
		}
	}
	return out
}

// last returns the index of the call that gives k its level in moment, or -1.
func (a authority) last(moment []int, k channel.Key) int {
	return a.latest(moment, func(i int) bool {
		return a.calls[i].key == k || a.calls[i].key == 0
	})
}

// latest returns the index of the call of moment that acts last of those that match, or
// -1.
func (a authority) latest(moment []int, match func(i int) bool) int {
	last := -1
	for _, i := range moment {
		if match(i) && (last < 0 || a.calls[i].late || !a.calls[last].late) {
			last = i
		}
	}
	return last
}

// level is the level of a channel. One that is not a number is known only by its text,
// and only in the moment that gives it.
type level struct {
	levels
	text   string
	moment int
}

func fixed(v int) level {
	return level{lo: v, hi: v, text: strconv.Itoa(v), moment: -1}
}

// given returns the level that a call with the text value sets in moment.
func given(value string, moment int) level {
	l := levelOf(value)
	if l.constant() {
		return fixed(l.lo)
	}
	return level{levels: l, text: value, moment: moment}
}

// given returns the level that the call at index i sets in moment.
func (a authority) given(i, moment int) level { return given(a.calls[i].value, moment) }

// lower returns the lower one of a and b, or false when that is not known.
func lower(a, b level) (level, bool) {
	switch {
	case a == b, a.hi <= b.lo:
		return a, true
	case b.hi <= a.lo:
		return b, true
	}
	return level{}, false
}

// setting is a level that a program gives to a data channel.
type setting struct {
	user User
	// value is the text of the level.
	value string
}

// levelPlan is what happens to the levels that a program gives a time channel.
type levelPlan struct {
	// users are the data channels that take them over.
	users []User
	// base are the levels of data channels before any call that change.
	base []setting
	// calls holds the calls for data channels to make at each index of authority.calls:
	// in the place of a call for the time channel, or beside another one. It is nil
	// when no text gives the levels of v0.62.
	calls map[int][]setting
	// lowered holds the new level of each call for a data channel that changes, by its
	// index in authority.calls.
	lowered map[int]string
}

// plan returns what happens to the levels that a gives ch, whose data channels held
// are those that the program holds.
func (a authority) plan(ch Channel, held []User) levelPlan {
	p := levelPlan{
		users:   held,
		calls:   make(map[int][]setting),
		lowered: make(map[int]string),
	}
	if len(held) == 0 {
		// The program kept other writers from every data channel of ch.
		p.users = ch.Users
		if !a.sets(ch.Key) {
			return p
		}
	}
	for _, u := range p.users {
		if low := min(a.base(ch.Key), a.base(u.Key)); low < a.base(u.Key) {
			p.base = append(p.base, setting{user: u, value: strconv.Itoa(low)})
		}
		l := limit{authority: a, time: ch.Key, user: u.Key, held: len(held) > 0}
		if !l.keep(&p, u) {
			p.calls = nil
			return p
		}
	}
	return p
}

// limited is a state of a program: the level of a time channel, and the own level of
// one of its data channels.
type limited struct{ time, own level }

// limit is the time channel time and one of its data channels.
type limit struct {
	authority
	time, user channel.Key
	// held is false when the program holds no data channel of the time channel, so only
	// calls for that one count.
	held bool
}

// after returns the state that the moment with index m leaves from s.
func (l limit) after(s limited, moment []int, m int) limited {
	if own := l.last(moment, l.user); own >= 0 && l.held {
		s.own = l.given(own, m)
	}
	if time := l.last(moment, l.time); time >= 0 {
		s.time = l.given(time, m)
	} else if l.held {
		s.time = fixed(absolute)
	}
	return s
}

// states returns each state that the program can be in, or false when the level of one
// is not known.
func (l limit) states(moments [][]int) ([]limited, bool) {
	start := limited{time: fixed(l.base(l.time)), own: fixed(l.base(l.user))}
	if !l.held {
		start.own = fixed(absolute)
	}
	states, seen := []limited{start}, set.New(start)
	for i := 0; i < len(states); i++ {
		if _, ok := lower(states[i].time, states[i].own); !ok {
			return nil, false
		}
		for m, moment := range moments {
			if next := l.after(states[i], moment, m); !seen.Contains(next) {
				seen.Add(next)
				states = append(states, next)
			}
		}
	}
	return states, true
}

// leaves returns the level that the moment with index m leaves in the last of states.
// one is true when it leaves that level in each of them, and stays when it changes no
// level.
func (l limit) leaves(
	states []limited, moment []int, m int,
) (to level, one, stays bool) {
	one, stays = true, true
	for i, s := range states {
		next := l.after(s, moment, m)
		before, _ := lower(s.time, s.own)
		now, _ := lower(next.time, next.own)
		one = one && (i == 0 || now == to)
		stays = stays && now == before && now.constant()
		to = now
	}
	return to, one, stays
}

// keep adds to p the calls that give u its levels of v0.62, or returns false when no
// text does. A call can give one level only, so a moment that leaves two has none.
func (l limit) keep(p *levelPlan, u User) bool {
	moments, ok := l.moments()
	if !ok {
		return false
	}
	states, ok := l.states(moments)
	if !ok {
		return false
	}
	for m, moment := range moments {
		to, one, stays := l.leaves(states, moment, m)
		own := l.last(moment, l.user)
		if own >= 0 {
			stays = one && to == l.given(own, m)
		}
		if !stays {
			if !one || (!to.constant() && to.moment != m) || !l.set(p, u, moment, to) {
				return false
			}
		}
		// A step that waits to set the time channel stays, so it needs a call.
		step := moment[0]
		if c := l.calls[step]; c.waits && c.key == l.time && len(p.calls[step]) == 0 &&
			one && to.constant() {
			p.calls[step] = []setting{{user: u, value: to.text}}
		}
	}
	// A call can act in more than one moment, and its level must be right in each.
	for m, moment := range moments {
		to, one, stays := l.leaves(states, moment, m)
		if value, ok := l.gives(p, u, moment); ok {
			stays = one && to == given(value, m)
		}
		if !stays {
			return false
		}
	}
	return true
}

// gives returns the text of the level that the calls of p give u in moment, or false
// when none does.
func (l limit) gives(p *levelPlan, u User, moment []int) (string, bool) {
	value := func(i int) (string, bool) {
		if s, ok := lo.Find(p.calls[i], func(s setting) bool {
			return s.user.Key == u.Key
		}); ok {
			return s.value, true
		}
		if v, ok := p.lowered[i]; ok && l.calls[i].key == u.Key {
			return v, true
		}
		key := l.calls[i].key
		return l.calls[i].value, key == 0 || (key == u.Key && l.held)
	}
	last := l.latest(moment, func(i int) bool {
		_, ok := value(i)
		return ok
	})
	if last < 0 {
		return "", false
	}
	return value(last)
}

// set makes moment leave u the level to, or returns false when no text does.
func (l limit) set(p *levelPlan, u User, moment []int, to level) bool {
	at, own := l.last(moment, l.time), l.last(moment, l.user)
	// The level of a call that can fail goes in its place, not in a call that acts
	// without it.
	alone := at >= 0 && l.calls[at].key == l.time && l.calls[at].fails != "" &&
		l.latest(moment, func(i int) bool { return i == at || i == own }) == at
	if own >= 0 && l.calls[own].key != 0 && !alone {
		p.lowered[own] = to.text
		return true
	}
	if at < 0 {
		at = moment[max(0, slices.IndexFunc(moment, func(i int) bool {
			return l.calls[i].copies()
		}))]
	}
	beside := len(p.calls[at]) > 0 || l.calls[at].key != l.time
	if beside && !l.calls[at].copies() {
		return false
	}
	p.calls[at] = lo.Union(p.calls[at], []setting{{user: u, value: to.text}})
	return true
}

// lowered returns the plan that changes the level of the call at index i of
// authority.calls, and the new level.
func lowered(plans map[channel.Key]plan, i int) (plan, string, bool) {
	for _, p := range plans {
		if level, ok := p.levels.lowered[i]; ok && p.levels.calls != nil && !p.extra {
			return p, level, true
		}
	}
	return plan{}, "", false
}

// settings returns what the call at index i of a becomes: the calls to make in its
// place, with one for no channel first when it stays, and the plan that changes it. It
// returns false when nothing changes.
func (a authority) settings(plans map[channel.Key]plan, i int) ([]setting, plan, bool) {
	var (
		c   = a.calls[i]
		to  []setting
		own plan
	)
	for _, key := range slices.Sorted(maps.Keys(plans)) {
		p := plans[key]
		if !p.extra && len(p.levels.calls[i]) > 0 {
			to, own = append(to, p.levels.calls[i]...), p
		}
	}
	if p, ok := plans[c.key]; ok && !p.extra {
		return to, p, true
	}
	value := c.value
	if p, level, ok := lowered(plans, i); ok {
		value, own = level, p
	} else if len(to) == 0 {
		return nil, plan{}, false
	}
	return append([]setting{{value: value}}, to...), own, true
}

// report adds to res what a person must do at site, which gives key a level, for each
// time channel whose levels no text gives, and reports whether there is one.
func (a authority) report(
	res *Result, plans map[channel.Key]plan, key channel.Key, site Site, entry bool,
) bool {
	found := false
	for _, k := range slices.Sorted(maps.Keys(plans)) {
		p := plans[k]
		if p.extra || p.levels.calls != nil {
			continue
		}
		if a.sets(k) {
			if k == key {
				found = true
				res.Stops = append(res.Stops, Stop{
					Site: site, Channel: p.channel, Source: p.source,
					Authority: p.levels.users,
				})
			}
			continue
		}
		// The entry of a data channel is the place when it is above the time channel.
		if entry != (a.base(k) < a.base(key)) {
			continue
		}
		for _, u := range p.levels.users {
			if u.Key != key {
				continue
			}
			found = true
			l := Limit{Site: site, User: u, Level: -1}
			if entry {
				l.Level = a.base(k)
			}
			res.Limits = append(res.Limits, l)
		}
	}
	return found
}

// newAuthority returns what the texts and the graph nodes of a program set.
func newAuthority(texts []*source, nodes []nodeUse) authority {
	a := authority{def: absolute, entries: make(map[channel.Key]entry)}
	for _, t := range texts {
		if t.def != nil {
			a.def = *t.def
		}
		for _, st := range t.sites {
			if st.role == roleAuthority {
				a.entries[st.key] = st.entry(t)
			}
		}
		a.calls = append(a.calls, t.calls...)
	}
	for _, n := range nodes {
		if n.role == roleCommand {
			a.calls = append(a.calls, call{
				key:      n.key,
				value:    n.value,
				level:    levelOf(n.value),
				triggers: []string{n.trigger},
				source:   -1,
				node:     n.node,
			})
		}
	}
	return a
}

// entry returns the entry of an authority block that st names.
func (st site) entry(s *source) entry {
	e := entry{site: st, end: st.end, start: st.end}
	for e.start > st.ref.End && s.runes[e.start-1] >= '0' && s.runes[e.start-1] <= '9' {
		e.start--
	}
	e.level = levelOf(string(s.runes[e.start:e.end])).lo
	return e
}

// call returns the call of set_authority that fn, a node of a flow in the scope at, is.
func (s *source) call(fn parser.IFunctionContext, at *symbol.Symbol) call {
	c := s.arguments(fn)
	c.begin = fn.GetStart().GetStart()
	scope := fmt.Sprintf("%d %p ", s.index, at)
	if item, ok := fn.GetParent().(parser.ISingleInvocationContext); ok {
		c.start, c.end = c.begin, item.GetStop().GetStop()+1
		c.triggers = s.together(item, fn)
		return c
	}
	flow, entry, before := flowTo(fn)
	if flow == nil {
		return c
	}
	c.start, c.end = flow.GetStart().GetStart(), flow.GetStop().GetStop()+1
	c.sourceEnd = before.GetStop().GetStop() + 1
	if entry != nil {
		c.calls = true
		start := entry.GetStart().GetStart()
		c.triggers = []string{scope + string(s.runes[c.start:c.sourceEnd]) +
			string(s.runes[start:c.begin])}
		table, ok := entry.GetParent().(parser.IRoutingTableContext)
		if ok && len(table.AllRoutingEntry()) > 1 {
			c.start, c.sourceEnd = start, start
			c.end = entry.GetStop().GetStop() + 1
		}
		return c
	}
	switch {
	case acts(flow.GetParent(), fn):
		c.triggers = s.together(flow, fn)
		c.late = kind(flow) == inStage
	case kind(flow) == inSequence:
		// The value comes after the step before it, and the next step acts with it.
		c.triggers, c.waits = []string{s.moment(c.start)}, true
	default:
		from := string(s.runes[c.start:c.begin])
		// The value of an expression comes after the one of the channel that it reads.
		c.late = !slices.ContainsFunc(s.names, func(ref text.Reference) bool {
			return ref.Start == c.start && ref.End == c.sourceEnd
		})
		if key := s.reads(c.start, c.sourceEnd); key != 0 &&
			!hasCall(before) && flow.GetChildCount() == 3 &&
			flow.FlowOperator(0).ARROW() != nil {
			from = fmt.Sprintf("channel %d", key)
			if canFail(before) {
				c.fails = before.GetText()
			}
		}
		c.triggers = []string{scope + from}
	}
	c.calls = slices.ContainsFunc(
		flow.GetChildren()[:flow.GetChildCount()-1], hasCall,
	)
	return c
}

// isNumber reports whether e is a number above zero.
func isNumber[T antlr.ParserRuleContext](e T) bool {
	return constant.MatchString(e.GetText())
}

// canFail reports whether the expression tree can give no value for a sample: one with
// an index, a series, a division by what is not a number, or a sum that can be of
// strings.
func canFail(tree antlr.Tree) bool {
	switch tree := tree.(type) {
	case parser.IIndexOrSliceContext, parser.ISeriesLiteralContext:
		return true
	case parser.IMultiplicativeExpressionContext:
		for i, child := range tree.GetChildren() {
			if op, ok := child.(antlr.TerminalNode); ok && op.GetText() != "*" &&
				!isNumber(tree.UnaryExpression((i+1)/2)) {
				return true
			}
		}
	case parser.IAdditiveExpressionContext:
		if len(tree.AllPLUS()) > 0 &&
			!slices.ContainsFunc(tree.AllMultiplicativeExpression(), isNumber) {
			return true
		}
	}
	return slices.ContainsFunc(tree.GetChildren(), canFail)
}

// moment returns the trigger of the calls that act with the statement at start.
func (s *source) moment(start int) string {
	return fmt.Sprintf("%d %d", s.index, start)
}

// reads returns the channel that the text from start to end reads when that is the only
// name in it, or 0.
func (s *source) reads(start, end int) (key channel.Key) {
	for _, ref := range s.names {
		if ref.Start < start || ref.Start >= end {
			continue
		}
		st, _ := lo.Find(s.sites, func(st site) bool {
			return st.ref.Start == ref.Start
		})
		if st.key == 0 || (key != 0 && st.key != key) {
			return 0
		}
		key = st.key
	}
	return key
}

// arguments returns the call of set_authority that fn is, with its channel and level.
func (s *source) arguments(fn parser.IFunctionContext) call {
	c := call{source: s.index, level: levels{hi: absolute}, triggers: []string{""}}
	give := func(name string, e parser.IExpressionContext) {
		start, end := e.GetStart().GetStart(), e.GetStop().GetStop()+1
		if name == "value" {
			c.value = string(s.runes[start:end])
			c.level = levelOf(c.value)
			c.valueStart, c.valueEnd = start, end
			return
		}
		if i := slices.IndexFunc(s.sites, func(st site) bool {
			return st.ref.Start == start
		}); i >= 0 {
			c.site, c.key = s.sites[i], s.sites[i].key
		}
	}
	if named := fn.InputValues().NamedInputValues(); named != nil {
		for _, v := range named.AllNamedInputValue() {
			give(v.IDENTIFIER().GetText(), v.Expression())
		}
	} else if positions := fn.InputValues().AnonymousInputValues(); positions != nil {
		for i, e := range positions.AllExpression() {
			give([]string{"value", channelInput}[min(i, 1)], e)
		}
	}
	return c
}

// flowTo returns the flow that ends in fn, the entry of a routing table that fn is in,
// if any, and the node before fn or the table. The flow is nil with no such flow.
func flowTo(fn parser.IFunctionContext) (
	flow parser.IFlowStatementContext,
	entry parser.IRoutingEntryContext,
	before antlr.ParserRuleContext,
) {
	node, ok := fn.GetParent().(parser.IFlowNodeContext)
	if !ok {
		return nil, nil, nil
	}
	last := antlr.Tree(node)
	if entry, ok = node.GetParent().(parser.IRoutingEntryContext); ok {
		last = entry.GetParent()
	}
	flow, ok = last.GetParent().(parser.IFlowStatementContext)
	if !ok || last != flow.GetChild(flow.GetChildCount()-1) {
		return nil, nil, nil
	}
	before, ok = flow.GetChild(flow.GetChildCount() - 3).(antlr.ParserRuleContext)
	if !ok {
		return nil, nil, nil
	}
	return flow, entry, before
}

// place is what the item of a body is an item of.
type place int

const (
	inProgram place = iota
	inStage
	inSequence
)

// kind returns what item, a statement, is an item of.
func kind(item antlr.Tree) place {
	parent, ok := item.GetParent().(parser.IBodyItemContext)
	if !ok {
		return inProgram
	}
	switch parent.GetParent().GetParent().(type) {
	case parser.IStageDeclarationContext:
		return inStage
	case parser.ISequenceDeclarationContext:
		return inSequence
	}
	return inProgram
}

// constant matches a source that gives its value when its stage or step starts.
var constant = regexp.MustCompile(`^[\d.]*[1-9][\d.]*$`)

// acts reports whether tree is an item of a body that calls what fn calls when its
// stage or step starts: the call alone, or a constant that flows to it.
func acts(tree antlr.Tree, fn parser.IFunctionContext) bool {
	item, ok := tree.(parser.IBodyItemContext)
	if !ok {
		return false
	}
	own := item.GetStop().GetTokenIndex() == fn.GetStop().GetTokenIndex()
	if single := item.SingleInvocation(); single != nil {
		return own ||
			(single.Function() != nil && callee(single.Function()) == callee(fn))
	}
	flow := item.FlowStatement()
	if flow == nil || flow.GetChildCount() != 3 || len(flow.AllFlowNode()) != 2 ||
		!constant.MatchString(flow.FlowNode(0).GetText()) {
		return false
	}
	to := flow.FlowNode(1).Function()
	return own || (to != nil && callee(to) == callee(fn))
}

// together returns the triggers of the call fn, which item, a statement that acts,
// makes. All calls of a stage act in one cycle, and so do those of steps that follow
// each other in a sequence. The start of a stage or a sequence acts with the statements
// beside it, and a flow that starts it too is a second trigger.
func (s *source) together(item antlr.Tree, fn parser.IFunctionContext) []string {
	own, ok := item.GetParent().(parser.IBodyItemContext)
	if !ok {
		return []string{s.moment(fn.GetStart().GetStart())}
	}
	body, ok := own.GetParent().(parser.IBodyContext)
	if !ok {
		return []string{s.moment(fn.GetStart().GetStart())}
	}
	begin := body.BodyItem(0).GetStart().GetStart()
	first := begin
	if kind(item) == inSequence {
		var waits bool
		if first, waits = firstStep(body, own, fn); waits {
			return []string{s.moment(first)}
		}
	}
	alone, outer := []string{s.moment(first)}, body.GetParent()
	if first != begin || kind(outer) == inProgram {
		return alone
	}
	out := s.together(outer, fn)
	if n, ok := outer.(interface{ IDENTIFIER() antlr.TerminalNode }); ok &&
		n.IDENTIFIER() != nil && s.entered.Contains(n.IDENTIFIER().GetText()) {
		out = append(out, alone...)
	}
	return out
}

// firstStep returns the start of the first step of body that acts in one cycle with the
// step own, which makes the call fn. waits is true when that is the step before the
// calls, whose value starts them.
func firstStep(
	body parser.IBodyContext,
	own parser.IBodyItemContext,
	fn parser.IFunctionContext,
) (first int, waits bool) {
	first = own.GetStart().GetStart()
	for _, step := range slices.Backward(body.AllBodyItem()) {
		start := step.GetStart().GetStart()
		if start >= first {
			continue
		}
		if !acts(step, fn) {
			if ends(step, fn) {
				return start, true
			}
			return first, false
		}
		first = start
	}
	return first, false
}

// ends reports whether item is a flow that ends in a call of what fn calls.
func ends(item parser.IBodyItemContext, fn parser.IFunctionContext) bool {
	flow := item.FlowStatement()
	if flow == nil {
		return false
	}
	nodes := flow.AllFlowNode()
	if len(nodes) == 0 {
		return false
	}
	to := nodes[len(nodes)-1].Function()
	return to != nil && callee(to) == callee(fn)
}

// callee returns the text of the name that fn calls.
func callee(fn parser.IFunctionContext) string {
	name, _, _ := strings.Cut(fn.GetText(), "(")
	return name
}

// hasCall reports whether tree calls a function.
func hasCall(tree antlr.Tree) bool {
	switch tree.(type) {
	case parser.IFunctionContext, parser.IFunctionCallSuffixContext:
		return true
	}
	return slices.ContainsFunc(tree.GetChildren(), hasCall)
}

// setsLevel reports whether st gives a level to its channel.
func (st site) setsLevel() bool {
	return st.role == roleCommand || st.role == roleAuthority
}

// settleCalls changes the calls that set the level of a channel in the plans.
func (c *conversion) settleCalls() {
	for i, call := range c.levels.calls {
		if call.source != c.index {
			continue
		}
		if c.levels.report(c.res, c.plans, call.key, c.at(call.site), false) {
			continue
		}
		to, p, ok := c.levels.settings(c.plans, i)
		if !ok {
			continue
		}
		edits, ok := c.settle(call, to, c.inside(call))
		if !ok {
			c.stop(call.site, p, nil)
			continue
		}
		if len(to) == 0 {
			// The edits inside the removed text go with it.
			c.changes = slices.DeleteFunc(c.changes, func(ch change) bool {
				return ch.edits[0].Start >= edits[0].Start &&
					ch.edits[0].End <= edits[0].End
			})
		}
		c.changes = append(c.changes, change{edits: edits, site: call.site, plan: p})
	}
}

// inside returns the edits so far in the flow of call.
func (c *conversion) inside(call call) []text.Edit {
	var edits []text.Edit
	for _, ch := range c.changes {
		for _, e := range ch.edits {
			if e.Start >= call.start && e.End <= call.end {
				edits = append(edits, e)
			}
		}
	}
	return edits
}

// warnImports adds a Limit for each level that settleEntries lowered, when a module of
// a user can hold a call that raised it in v0.62.
func (c *conversion) warnImports() {
	if !c.modules {
		return
	}
	for _, key := range slices.Sorted(maps.Keys(c.plans)) {
		p := c.plans[key]
		if p.extra || p.levels.calls == nil {
			continue
		}
		for _, b := range p.levels.base {
			e, ok := c.levels.entries[b.user.Key]
			if !ok {
				e = c.levels.entries[key]
			}
			c.res.Limits = append(c.res.Limits, Limit{
				Site: c.at(e.site), User: b.user, Level: c.levels.base(key),
				Imported: true,
			})
		}
	}
}

// settleEntries changes the entries of the authority block for channels in the plans.
func (c *conversion) settleEntries() {
	for _, st := range c.sites {
		if st.role != roleAuthority {
			continue
		}
		c.levels.report(c.res, c.plans, st.key, c.at(st), true)
		p, ok := c.plans[st.key]
		if !ok || p.extra || p.levels.calls == nil {
			continue
		}
		edits := c.rebase(c.levels, c.levels.entries[st.key], p.levels)
		c.join(edits[len(edits)-1])
		c.changes = append(c.changes, change{edits: edits, site: st, plan: p})
	}
	// With no entry, the time channel has the default level, and only data channels
	// with
	// an entry have a higher one.
	for key, p := range c.plans {
		if _, ok := c.levels.entries[key]; ok || p.levels.calls == nil || p.extra {
			continue
		}
		for _, b := range p.levels.base {
			own := c.levels.entries[b.user.Key]
			if !slices.ContainsFunc(c.sites, func(st site) bool {
				return st.role == roleAuthority && st.ref == own.site.ref
			}) {
				continue
			}
			c.changes = append(c.changes, change{
				edits: []text.Edit{{Start: own.start, End: own.end, Text: b.value}},
				site:  own.site,
				plan:  p,
			})
		}
	}
}

// join makes the removals before next, the last one of a block, leave it the blank
// runes that it takes.
func (c *conversion) join(next text.Edit) {
	for _, ch := range slices.Backward(c.changes) {
		e := &ch.edits[len(ch.edits)-1]
		if e.Start >= next.Start || e.End <= next.Start {
			continue
		}
		e.Start, _, _ = c.line(e.Start, e.End)
		e.End = next.Start
		next = *e
	}
}

// settle returns the edits that put to in the place of c, or false when no text does.
// inner are the edits of the other references of the flow of c.
func (s *source) settle(c call, to []setting, inner []text.Edit) ([]text.Edit, bool) {
	set := func(to setting) ([]text.Edit, bool) {
		var edits []text.Edit
		if to.user.Key != 0 {
			edit, ok := c.site.ref.Edit(to.user.Path, c.site.scope.Captures)
			if !ok {
				return nil, false
			}
			edits = append(edits, edit)
		}
		if to.value != c.value {
			edits = append(edits, text.Edit{
				Start: c.valueStart, End: c.valueEnd, Text: to.value,
			})
		}
		return edits, true
	}
	if len(to) == 0 {
		switch {
		case c.end == 0 || c.waits:
			return nil, false
		case c.calls && c.sourceEnd > c.start:
			return []text.Edit{{Start: c.sourceEnd, End: c.end}}, true
		}
		return []text.Edit{s.removal(c.start, s.comma(c.end))}, true
	}
	edits, ok := set(to[0])
	if !ok || (len(to) > 1 && !c.copies()) {
		return nil, false
	}
	start := c.start
	if c.waits {
		start = c.begin
	}
	var more strings.Builder
	for _, t := range to[1:] {
		own, ok := set(t)
		if !ok {
			return nil, false
		}
		for _, e := range inner {
			if e.Start >= start && e.Start != c.site.ref.Start {
				own = append(own, e)
			}
		}
		for i := range own {
			own[i].Start -= start
			own[i].End -= start
		}
		more.WriteString("\n" + s.indent(c.start))
		more.WriteString(text.Rewrite(string(s.runes[start:c.end]), own))
	}
	if more.Len() > 0 {
		edits = append(edits, text.Edit{Start: c.end, End: c.end, Text: more.String()})
	}
	return edits, true
}

// comma returns the end of the comma that follows the item of a body that ends at end,
// or end with none.
func (s *source) comma(end int) int {
	next := end
	for next < len(s.runes) && blank(s.runes[next]) {
		next++
	}
	if next < len(s.runes) && s.runes[next] == ',' {
		return next + 1
	}
	return end
}

// indent returns the blank runes that start the line of the rune at i.
func (s *source) indent(i int) string {
	start := i
	for start > 0 && s.runes[start-1] != '\n' {
		start--
	}
	end := start
	for end < i && blank(s.runes[end]) {
		end++
	}
	return string(s.runes[start:end])
}

// rebase returns the edit that puts the changed levels of p in the place of the entry e
// of the time channel.
func (s *source) rebase(a authority, e entry, p levelPlan) []text.Edit {
	var (
		edits []text.Edit
		added []string
	)
	for _, b := range p.base {
		if own, ok := a.entries[b.user.Key]; ok {
			edits = append(
				edits, text.Edit{Start: own.start, End: own.end, Text: b.value},
			)
			continue
		}
		added = append(added, parser.ChannelText(b.user.Path, e.site.scope.Captures)+
			" "+b.value)
	}
	if len(added) == 0 {
		return append(edits, s.removal(e.site.start, e.site.end))
	}
	sep := " "
	if _, _, alone := s.line(e.site.start, e.site.end); alone {
		sep = "\n" + s.indent(e.site.start)
	}
	return append(edits, text.Edit{
		Start: e.site.start, End: e.site.end, Text: strings.Join(added, sep),
	})
}
