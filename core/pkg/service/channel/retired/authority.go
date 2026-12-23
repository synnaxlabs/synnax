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
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
)

// In v0.62, a sample of a data channel was stored only when its writer held both the
// data channel and its time channel, so the level of an Arc on a data channel was the
// lower one of its two levels. A call that set the level of a data channel, with none
// for the time channel beside it, also set the level of the time channel to the highest
// of its data channels, so the time channel did not limit them any more. The last one
// of
// the calls in one cycle gave the level.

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
	// trigger tells what makes the call. Two calls with one trigger act together.
	trigger string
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
	// calls is true when the flow calls another function before the call.
	calls bool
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

// reach returns the lowest and the highest level that the program gives k.
func (a authority) reach(k channel.Key) levels {
	l := levels{lo: a.base(k), hi: a.base(k)}
	for _, c := range a.calls {
		if c.key == k || c.key == 0 {
			l.lo, l.hi = min(l.lo, c.level.lo), max(l.hi, c.level.hi)
		}
	}
	return l
}

// last returns the index of the call that gives k its level when the call at index i
// acts, or -1 when none does.
func (a authority) last(i int, k channel.Key) int {
	for j, o := range slices.Backward(a.calls) {
		if (o.key == k || o.key == 0) &&
			(j == i || (o.trigger != "" && o.trigger == a.calls[i].trigger)) {
			return j
		}
	}
	return -1
}

// limits reports whether the level of time can be lower than the one of data. It looks
// at
// calls with different triggers as if each acted in a cycle of its own.
func (a authority) limits(time, data channel.Key) bool {
	if a.base(time) < a.base(data) {
		return true
	}
	for i := range a.calls {
		t, d := a.last(i, time), a.last(i, data)
		if t < 0 || t == d {
			continue
		}
		if d < 0 || (a.calls[t].value != a.calls[d].value &&
			a.calls[t].level.lo < a.calls[d].level.hi) {
			return true
		}
	}
	return false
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
	// calls holds the calls that take the place of each call for the time channel, by
	// its index in authority.calls. It is nil when no text gives the levels of v0.62.
	calls map[int][]setting
	// lowered holds the new level of each call for a data channel that acts together
	// with a call for the time channel, by its index in authority.calls.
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
	}
	if !a.sets(ch.Key) {
		return p
	}
	time := a.reach(ch.Key)
	for _, u := range p.users {
		if low := min(a.base(ch.Key), a.base(u.Key)); low < a.base(u.Key) {
			p.base = append(p.base, setting{user: u, value: strconv.Itoa(low)})
		}
		data := a.reach(u.Key)
		if time.lo >= data.hi || !a.limits(ch.Key, u.Key) {
			continue
		}
		if a.lifted(ch.Key, u.Key, p.users) {
			p.calls = nil
			return p
		}
		for i, c := range a.calls {
			if a.last(i, ch.Key) != i {
				continue
			}
			j := a.last(i, u.Key)
			if j == i || (j >= 0 && a.calls[j].value == c.value) {
				continue
			}
			own, value := data, c.value
			if j >= 0 {
				own = a.calls[j].level
			}
			if c.level.hi > own.lo {
				if !c.level.constant() || !own.constant() {
					p.calls = nil
					return p
				}
				value = strconv.Itoa(own.lo)
			}
			if j < 0 || a.calls[j].key == 0 {
				p.calls[i] = append(p.calls[i], setting{user: u, value: value})
			} else if value != a.calls[j].value {
				p.lowered[j] = value
			}
		}
	}
	return p
}

// lowered returns the plan that lowers the call at index i of authority.calls, and the
// new level.
func lowered(plans map[channel.Key]plan, i int) (plan, string, bool) {
	for _, p := range plans {
		if level, ok := p.levels.lowered[i]; ok && p.levels.calls != nil && !p.extra {
			return p, level, true
		}
	}
	return plan{}, "", false
}

// lifted reports whether a call for another one of users ends the limit that the time
// channel puts on user, which no call for user shows.
func (a authority) lifted(time, user channel.Key, users []User) bool {
	for i, c := range a.calls {
		if c.key != user && a.last(i, time) < 0 && a.last(i, user) < 0 &&
			slices.ContainsFunc(users, func(u User) bool { return u.Key == c.key }) {
			return true
		}
	}
	return false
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
				key:     n.key,
				value:   n.value,
				level:   levelOf(n.value),
				trigger: n.trigger,
				source:  -1,
				node:    n.node,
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
	c := call{source: s.index, level: levels{hi: absolute}}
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
	key := func(from, to int) {
		c.trigger = fmt.Sprintf("%d %p %s", s.index, at, string(s.runes[from:to]))
	}
	begin := fn.GetStart().GetStart()
	if item, ok := fn.GetParent().(parser.ISingleInvocationContext); ok {
		c.start, c.end = begin, item.GetStop().GetStop()+1
		c.trigger = fmt.Sprintf("%d %p %d", s.index, at, together(item, fn))
		return c
	}
	node, ok := fn.GetParent().(parser.IFlowNodeContext)
	if !ok {
		return c
	}
	var (
		last  = antlr.Tree(node)
		entry parser.IRoutingEntryContext
	)
	if entry, ok = node.GetParent().(parser.IRoutingEntryContext); ok {
		last = entry.GetParent()
	}
	flow, ok := last.GetParent().(parser.IFlowStatementContext)
	if !ok || last != flow.GetChild(flow.GetChildCount()-1) {
		return c
	}
	before, ok := flow.GetChild(flow.GetChildCount() - 3).(antlr.ParserRuleContext)
	if !ok {
		return c
	}
	c.start, c.end = flow.GetStart().GetStart(), flow.GetStop().GetStop()+1
	c.sourceEnd = before.GetStop().GetStop() + 1
	if entry != nil {
		c.calls = true
		key(c.start, c.sourceEnd)
		start := entry.GetStart().GetStart()
		c.trigger += string(s.runes[start:begin])
		if len(entry.GetParent().(parser.IRoutingTableContext).AllRoutingEntry()) > 1 {
			c.start, c.sourceEnd = start, start
			c.end = entry.GetStop().GetStop() + 1
		}
		return c
	}
	if key(c.start, begin); acts(flow.GetParent(), fn) {
		c.trigger = fmt.Sprintf("%d %p %d", s.index, at, together(flow, fn))
	} else if kind(flow) == inSequence {
		// The flow waits for a value that comes after the step before it.
		c.trigger = ""
	}
	for _, child := range flow.GetChildren()[:flow.GetChildCount()-1] {
		c.calls = c.calls || hasCall(child)
	}
	return c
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
var constant = regexp.MustCompile(`^[1-9]\d*$`)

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

// together returns the start of the first of the calls that act in one cycle with item,
// a statement that acts. All of a stage do. A sequence makes the calls of steps that
// follow each other in one cycle.
func together(item antlr.Tree, fn parser.IFunctionContext) int {
	own, ok := item.GetParent().(parser.IBodyItemContext)
	if !ok {
		return fn.GetStart().GetStart()
	}
	body := own.GetParent().(parser.IBodyContext)
	if kind(item) == inStage {
		return body.GetStart().GetStart()
	}
	first := own.GetStart().GetStart()
	for _, other := range slices.Backward(body.AllBodyItem()) {
		if start := other.GetStart().GetStart(); start < first {
			if !acts(other, fn) {
				break
			}
			first = start
		}
	}
	return first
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
		if p, level, ok := lowered(c.plans, i); ok && call.source == c.index {
			c.changes = append(c.changes, change{
				edits: []text.Edit{
					{
						Start: call.valueStart,
						End:   call.valueEnd,
						Text:  level,
					},
				},
				site: call.site,
				plan: p,
			})
			continue
		}
		p, ok := c.plans[call.key]
		if !ok || call.source != c.index || p.extra {
			continue
		}
		if p.levels.calls == nil {
			c.stop(call.site, p, nil, false)
			continue
		}
		to := p.levels.calls[i]
		edits, ok := c.settle(call, to, c.inside(call))
		if !ok {
			c.stop(call.site, p, nil, false)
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

// settleEntries changes the entries of the authority block for channels in the plans.
func (c *conversion) settleEntries() {
	for _, st := range c.sites {
		p, ok := c.plans[st.key]
		if !ok || st.role != roleAuthority || p.extra {
			continue
		}
		if p.levels.calls == nil {
			c.stop(st, p, nil, false)
			continue
		}
		edits := c.rebase(c.levels, c.levels.entries[st.key], p.levels)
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

// settle returns the edits that put to in the place of c, or false when no text does.
// inner are the edits of the other references of the flow of c.
func (s *source) settle(c call, to []setting, inner []text.Edit) ([]text.Edit, bool) {
	taken := c.site.scope.Captures
	set := func(to setting) ([]text.Edit, bool) {
		edit, ok := c.site.ref.Edit(to.user.Path, taken)
		edits := []text.Edit{edit}
		if to.value != c.value {
			edits = append(edits, text.Edit{
				Start: c.valueStart, End: c.valueEnd, Text: to.value,
			})
		}
		return edits, ok
	}
	if len(to) == 0 {
		switch {
		case c.end == 0:
			return nil, false
		case c.calls && c.sourceEnd > c.start:
			return []text.Edit{{Start: c.sourceEnd, End: c.end}}, true
		}
		return []text.Edit{s.removal(c.start, s.comma(c.end))}, true
	}
	edits, ok := set(to[0])
	if !ok || (len(to) > 1 && (c.end == 0 || c.calls)) {
		return nil, false
	}
	var more strings.Builder
	for _, t := range to[1:] {
		own, ok := set(t)
		if !ok {
			return nil, false
		}
		own = append(own, inner...)
		for i := range own {
			own[i].Start -= c.start
			own[i].End -= c.start
		}
		more.WriteString("\n" + s.indent(c.start))
		more.WriteString(text.Rewrite(string(s.runes[c.start:c.end]), own))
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
