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
	"context"
	"regexp"
	"slices"
	"strings"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/x/set"
)

// timeModule is the name of the module of time.of.
const timeModule = "time"

// role is what a use of a channel does with it.
type role uint8

const (
	roleRead role = iota
	// roleTimeOf reads the channel as the argument of time.of.
	roleTimeOf
	// roleWrite writes the channel, or gives it to an input that a function writes.
	roleWrite
	// roleAuthority is an entry of an authority block.
	roleAuthority
	// roleCommand sets the authority of the channel in a call.
	roleCommand
)

// site is a reference of a text that binds a channel.
type site struct {
	ref  text.Reference
	key  channel.Key
	role role
	// from is the path of the channel that a plain flow copies to the target of a
	// write.
	from string
	// callee and param are the function and the input that take the channel. With no
	// param, index is the position of the input.
	callee parser.Name
	param  string
	index  int
	// start and end are the runes of the entry of an authority block.
	start, end int
	scope      *symbol.Symbol
}

// source is a text of a program with its uses of channels.
type source struct {
	src   channelv1.Source
	index int
	runes []rune
	sites []site
	// writes are the channels that the functions of the text write.
	writes set.Set[channel.Key]
	// errors is the number of errors that the analysis reports.
	errors int
	// time is the name of the time module in the text, or "" when the text does not
	// import it.
	time string
}

type converter struct {
	facts Facts
	names names
}

// analyze analyzes the text of src.
func (c converter) analyze(
	ctx context.Context,
	src channelv1.Source,
) (channelv1.Analysis, bool, error) {
	ambient := c.facts.Ambient
	if src.Form == channelv1.FormCalculation {
		// A calculation calls time.of with no import.
		ambient = slices.Clone(ambient)
		for i, sym := range ambient {
			if sym.Kind == symbol.KindModule && sym.Name == timeModule {
				ambient[i] = &symbol.Symbol{
					Name:   timeModule,
					Kind:   symbol.KindModuleAlias,
					Target: sym,
				}
			}
		}
	}
	return channelv1.Rewriter{Ambient: ambient}.Analyze(ctx, src, c.names)
}

// read returns the uses of channels in src, the text at index. It reports false when
// the text does not parse.
func (c converter) read(
	ctx context.Context,
	index int,
	src channelv1.Source,
) (*source, bool, error) {
	a, ok, err := c.analyze(ctx, src)
	if err != nil || !ok {
		return nil, false, err
	}
	s := &source{
		src:    src,
		index:  index,
		runes:  []rune(src.Text),
		writes: make(set.Set[channel.Key]),
		errors: len(a.Diagnostics.Errors()),
		time:   timeModule,
	}
	s.collect(a.Scope)
	if src.Form == channelv1.FormProgram || src.Form == channelv1.FormModule {
		s.time = importedTime(a.Scope)
	}
	uses := make(roles)
	if src.Form != channelv1.FormCalculation {
		uses.walk(a.AST)
	}
	for _, ref := range text.References(src.Text, parser.Config{}) {
		column := ref.Column
		if ref.Line == 1 {
			column += a.Shift
		}
		at := symbol.ScopeAt(a.Scope, ref.Line, column)
		sym, bound, err := text.Bind(ctx, at, ref.Name)
		if err != nil {
			return nil, false, err
		}
		if !bound || sym == nil {
			continue
		}
		st := uses[ref.Start]
		st.ref, st.key, st.scope = ref, channel.Key(sym.ID), at
		if st.role == roleRead {
			st.role = s.argument(ref)
		}
		if st.role == roleRead && st.callee.Head != "" {
			if fn, err := at.ResolveName(ctx, st.callee); err == nil && st.writes(fn) {
				st.role = roleWrite
			}
		}
		if st.from != "" {
			from, _, err := text.Bind(ctx, at, uses.name(st.from))
			if err != nil {
				return nil, false, err
			}
			if from == nil {
				st.from = ""
			}
		}
		s.sites = append(s.sites, st)
	}
	return s, true, nil
}

// collect adds to s.writes the channels that the functions at and under sym write.
func (s *source) collect(sym *symbol.Symbol) {
	if sym.Kind == symbol.KindModuleAlias {
		return
	}
	children := sym.Children()
	for key := range sym.Channels.Write {
		// A function holds a write to one of its inputs by the ID of the input.
		if !slices.ContainsFunc(children, func(c *symbol.Symbol) bool {
			return c.Kind == symbol.KindInput && c.ID == int(key)
		}) {
			s.writes.Add(channel.Key(key))
		}
	}
	for _, child := range children {
		s.collect(child)
	}
}

// writes reports whether fn writes the input that takes the channel of st.
func (st site) writes(fn *symbol.Symbol) bool {
	param := st.param
	if param == "" {
		if st.index >= len(fn.Type.Inputs) {
			return false
		}
		param = fn.Type.Inputs[st.index].Name
	}
	c := types.Channels{Read: map[uint32]string{}, Write: map[uint32]string{}}
	symbol.ResolveInputChannel(&c, fn, param, uint32(st.key), "")
	_, written := c.Write[uint32(st.key)]
	return written
}

// importedTime returns the name that root imports the time module by, or "".
func importedTime(root *symbol.Symbol) string {
	for _, child := range root.Children() {
		if child.Kind == symbol.KindModuleAlias &&
			child.Target != nil &&
			child.Target.Name == timeModule {
			return child.Name
		}
	}
	return ""
}

var (
	// timeOfCall matches the text before the argument of time.of.
	timeOfCall = regexp.MustCompile(`(\w+)\s*\.\s*of\s*\(\s*(?:channel\s*=\s*)?$`)
	// authorityCall matches the text before the channel of set_authority.
	authorityCall = regexp.MustCompile(`set_authority\s*\([^()]*channel\s*=\s*$`)
)

// argument returns the role of ref, which is not the target of a write.
func (s *source) argument(ref text.Reference) role {
	before := string(s.runes[:ref.Start])
	if m := timeOfCall.FindStringSubmatch(before); m != nil && m[1] == s.time {
		return roleTimeOf
	}
	if authorityCall.MatchString(before) {
		return roleCommand
	}
	return roleRead
}

// roles holds the uses of a text that are not reads, by the offset in runes of the
// name.
type roles map[int]site

// name returns the name that text, which roles took from a flow, holds.
func (roles) name(text string) parser.Name {
	if strings.HasPrefix(text, "'") {
		return parser.QuotedName(text)
	}
	head, tail, _ := strings.Cut(text, ".")
	return parser.Name{Head: head, Tail: tail}
}

func (r roles) walk(tree antlr.Tree) {
	switch n := tree.(type) {
	case parser.IAssignmentContext:
		r[n.GetStart().GetStart()] = site{role: roleWrite}
	case parser.IAuthorityEntryContext:
		if name := parser.AuthorityEntryName(n); name.Head != "" {
			start := n.GetStart().GetStart()
			r[start] = site{
				role:  roleAuthority,
				start: start,
				end:   n.GetStop().GetStop() + 1,
			}
		}
	case parser.IFlowStatementContext:
		if nodes := n.AllFlowNode(); len(nodes) > 0 &&
			antlr.Tree(nodes[len(nodes)-1]) == n.GetChild(n.GetChildCount()-1) {
			var from string
			if len(nodes) == 2 && len(n.AllRoutingTable()) == 0 &&
				n.FlowOperator(0).ARROW() != nil && nodes[0].Identifier() != nil {
				from = nodes[0].GetText()
			}
			r.sink(nodes[len(nodes)-1], from)
		}
	case parser.IFunctionContext:
		r.inputs(n)
	case parser.IRoutingEntryContext:
		if nodes := n.AllFlowNode(); len(nodes) > 0 {
			r.sink(nodes[len(nodes)-1], "")
		}
	}
	for _, child := range tree.GetChildren() {
		r.walk(child)
	}
}

// inputs marks the channels that the inputs of fn, a node of a flow, take.
func (r roles) inputs(fn parser.IFunctionContext) {
	callee := parser.Name{}
	if q := fn.QualifiedIdentifier(); q != nil {
		callee = r.name(q.GetText())
	} else if id := fn.IDENTIFIER(); id != nil {
		callee.Head = id.GetText()
	}
	values := fn.InputValues()
	if values == nil {
		return
	}
	if named := values.NamedInputValues(); named != nil {
		for _, v := range named.AllNamedInputValue() {
			if e := v.Expression(); e != nil {
				r[e.GetStart().GetStart()] = site{
					callee: callee, param: v.IDENTIFIER().GetText(),
				}
			}
		}
	}
	if anonymous := values.AnonymousInputValues(); anonymous != nil {
		for i, e := range anonymous.AllExpression() {
			r[e.GetStart().GetStart()] = site{callee: callee, index: i}
		}
	}
}

// sink marks the last node of a flow, which writes the channel that it names.
func (r roles) sink(node parser.IFlowNodeContext, from string) {
	if id := node.Identifier(); id != nil {
		r[id.GetStart().GetStart()] = site{role: roleWrite, from: from}
	}
}

// change is an edit with what it does for the result.
type change struct {
	edit text.Edit
	site site
	plan plan
	// reads is true when the edit replaces a read.
	reads bool
}

// convert returns the text of s with the changes of plans, and adds to res what it
// changed and what stays.
func (c converter) convert(
	ctx context.Context,
	s *source,
	plans map[channel.Key]plan,
	res *Result,
) (string, error) {
	var changes []change
	stop := func(st site, p plan, writes []Write) {
		res.Stops = append(res.Stops, Stop{
			Site:    s.at(st),
			Channel: p.channel,
			Writes:  writes,
			Source:  p.source,
		})
	}
	for _, st := range s.sites {
		p, ok := plans[st.key]
		if !ok {
			continue
		}
		edit, ok := s.edit(st, p)
		switch {
		case ok:
			changes = append(changes, change{
				edit:  edit,
				site:  st,
				plan:  p,
				reads: st.role == roleRead || st.role == roleTimeOf,
			})
		case st.role == roleWrite || p.indirect:
			stop(st, p, p.writes)
		default:
			stop(st, p, nil)
		}
	}
	good, err := c.good(ctx, s, changes)
	if err != nil {
		return "", err
	}
	kept := changes[:0:0]
	for i, ch := range changes {
		if !good[i] {
			stop(ch.site, ch.plan, nil)
			continue
		}
		kept = append(kept, ch)
		if ch.reads {
			res.Reads = append(res.Reads, Read{
				Site:    s.at(ch.site),
				Channel: ch.plan.channel,
				Source:  ch.plan.source,
			})
		}
	}
	return s.apply(kept), nil
}

// at returns the place of st in the program.
func (s *source) at(st site) Site {
	return Site{
		Source:   s.index,
		Function: s.src.Function,
		Line:     st.ref.Line,
		Column:   st.ref.Column,
	}
}

// edit returns the edit of st under p, or false when st stays.
func (s *source) edit(st site, p plan) (text.Edit, bool) {
	switch st.role {
	case roleAuthority:
		return s.removal(st), true
	case roleWrite:
		if !p.extra {
			return text.Edit{}, false
		}
		return st.ref.Edit(p.channel.Extra, st.scope.Captures)
	case roleCommand:
		return text.Edit{}, false
	}
	if p.indirect {
		return text.Edit{}, false
	}
	if st.role == roleTimeOf {
		return st.ref.Edit(p.source.Path, st.scope.Captures)
	}
	return st.ref.Replace(
		s.module() + ".of(" +
			parser.ChannelText(p.source.Path, st.scope.Captures) + ")",
	)
}

// module returns the name that the converted text calls time.of by.
func (s *source) module() string {
	if s.time == "" {
		return timeModule
	}
	return s.time
}

// removal returns the edit that removes the authority entry of st, with its line when
// the line holds nothing else.
func (s *source) removal(st site) text.Edit {
	blank := func(r rune) bool { return r == ' ' || r == '\t' }
	start, end := st.start, st.end
	for start > 0 && blank(s.runes[start-1]) {
		start--
	}
	for end < len(s.runes) && blank(s.runes[end]) {
		end++
	}
	if start > 0 && s.runes[start-1] == '\n' && end < len(s.runes) &&
		s.runes[end] == '\n' {
		return text.Edit{Start: start, End: end + 1}
	}
	return text.Edit{Start: st.start, End: end}
}

// apply returns the text of s with changes, and the import that they need.
func (s *source) apply(changes []change) string {
	edits := make([]text.Edit, 0, len(changes)+1)
	calls := false
	for _, ch := range changes {
		edits = append(edits, ch.edit)
		calls = calls || ch.site.role == roleRead
	}
	out := text.Rewrite(s.src.Text, edits)
	if s.time != "" || !calls {
		return out
	}
	head := "import " + timeModule + "\n"
	if !strings.HasPrefix(out, "import") {
		head += "\n"
	}
	return head + out
}

// good reports which of changes keep the text of s free of new errors. It analyzes the
// text with all of them, and with each alone only when the first shows a new error.
func (c converter) good(
	ctx context.Context,
	s *source,
	changes []change,
) ([]bool, error) {
	good := make([]bool, len(changes))
	if len(changes) == 0 {
		return good, nil
	}
	clean := func(changes []change) (bool, error) {
		src := s.src
		src.Text = s.apply(changes)
		a, ok, err := c.analyze(ctx, src)
		return ok && err == nil && len(a.Diagnostics.Errors()) <= s.errors, err
	}
	all, err := clean(changes)
	if err != nil {
		return nil, err
	}
	for i := range changes {
		if good[i] = all; all {
			continue
		}
		if good[i], err = clean(changes[i : i+1]); err != nil {
			return nil, err
		}
	}
	return good, nil
}
