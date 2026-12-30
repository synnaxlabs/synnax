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
	"unicode/utf8"

	"github.com/antlr4-go/antlr/v4"
	"github.com/samber/lo"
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
	// taken is true when a function takes the channel itself and not its value, or when
	// the text does not tell which. input is that input when the text holds the
	// function.
	taken bool
	input *symbol.Symbol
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
	// inputs holds the names of each input that takes a channel: its declaration and
	// its uses in the function.
	inputs map[*symbol.Symbol][]site
	// invoked are the names of the functions that an expression calls.
	invoked set.Set[string]
	// entered are the names that are nodes of flows, which start a stage or a sequence.
	entered set.Set[string]
	// names are the uses of names in the text.
	names []text.Reference
	// writes are the channels that the functions of the text write.
	writes set.Set[channel.Key]
	// def is the default level of the authority block, or nil with none.
	def *int
	// calls are the calls of set_authority.
	calls []call
	// modules is true when the text imports a module that a user wrote.
	modules bool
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
		inputs: make(map[*symbol.Symbol][]site),
		writes: make(set.Set[channel.Key]),
		errors: len(a.Diagnostics.Errors()),
		time:   timeModule,
	}
	s.collect(a.Scope)
	if src.Form == channelv1.FormProgram || src.Form == channelv1.FormModule {
		s.time = importedTime(a.Scope)
		s.modules = c.importsUser(a.AST)
	}
	uses := newRoles()
	if src.Form != channelv1.FormCalculation {
		uses.walk(a.AST)
	}
	s.def, s.invoked, s.entered = uses.def, uses.invoked, uses.entered
	s.names = text.References(src.Text, parser.Config{})
	for _, ref := range s.names {
		st, ok, err := s.site(ctx, a, uses, ref)
		if err != nil {
			return nil, false, err
		}
		if ok {
			s.sites = append(s.sites, st)
		}
	}
	for _, fn := range uses.calls {
		start := fn.GetStart()
		at := symbol.ScopeAt(a.Scope, start.GetLine(), start.GetColumn())
		sym, err := at.ResolveName(ctx, uses.callee(fn))
		if err == nil && setsAuthority(sym) {
			s.calls = append(s.calls, s.call(fn, at))
		}
	}
	return s, true, nil
}

// site returns the use that ref is in the text with the analysis a, or false when ref
// names no symbol.
func (s *source) site(
	ctx context.Context,
	a channelv1.Analysis,
	uses *roles,
	ref text.Reference,
) (site, bool, error) {
	column := ref.Column
	if ref.Line == 1 {
		column += a.Shift
	}
	at := symbol.ScopeAt(a.Scope, ref.Line, column)
	sym, bound, err := text.Bind(ctx, at, ref.Name)
	if err != nil || (bound && sym == nil) {
		return site{}, false, err
	}
	st := uses.sites[ref.Start]
	if !bound {
		in, err := at.ResolveName(ctx, ref.Name, symbol.WithoutUsageTracking)
		if err == nil && in.Kind == symbol.KindInput && in.Type.Kind == types.KindChan {
			st.ref, st.scope = ref, at
			if st.role == roleRead {
				st.role = s.argument(ref)
			}
			s.inputs[in] = append(s.inputs[in], st)
		}
		return site{}, false, nil
	}
	st.ref, st.key, st.scope = ref, channel.Key(sym.ID), at
	if st.role == roleRead {
		st.role = s.argument(ref)
	}
	if st.role == roleRead && st.callee.Head != "" {
		fn, err := at.ResolveName(ctx, st.callee)
		switch {
		case err != nil:
			st.taken = true
		case setsAuthority(fn):
			st.role = roleCommand
		case st.writes(fn):
			st.role = roleWrite
		default:
			st.taken, st.input = st.takenBy(fn)
		}
	}
	if st.from != "" {
		from, _, err := text.Bind(ctx, at, uses.name(st.from))
		if err != nil {
			return site{}, false, err
		}
		if from == nil {
			st.from = ""
		}
	}
	return st, true, nil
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
	i := st.inputOf(fn)
	if i < 0 {
		return false
	}
	c := types.Channels{Read: map[uint32]string{}, Write: map[uint32]string{}}
	symbol.ResolveInputChannel(&c, fn, fn.Type.Inputs[i].Name, uint32(st.key), "")
	_, written := c.Write[uint32(st.key)]
	return written
}

// takenBy reports whether fn takes the channel of st and not its value, and returns
// that input when the text of st holds fn.
func (st site) takenBy(fn *symbol.Symbol) (bool, *symbol.Symbol) {
	i := st.inputOf(fn)
	if i < 0 || fn.Type.Inputs[i].Type.Kind != types.KindChan {
		return false, nil
	}
	if _, ok := fn.AST.(parser.IFunctionDeclarationContext); !ok ||
		st.callee.Tail != "" {
		return true, nil
	}
	return true, fn.FindChild(fn.Type.Inputs[i].Name)
}

// inputOf returns the index in the inputs of fn of the input that takes the channel of
// st, or -1. A value with no name skips the input that the flow gives a value.
func (st site) inputOf(fn *symbol.Symbol) int {
	if st.param != "" {
		return slices.IndexFunc(fn.Type.Inputs, func(p types.Param) bool {
			return p.Name == st.param
		})
	}
	n := 0
	for i, p := range fn.Type.Inputs {
		if p.Name == fn.Trigger.Target {
			continue
		}
		if n == st.index {
			return i
		}
		n++
	}
	return -1
}

// importsUser reports whether the program ast imports a module that a user wrote, and
// not one of c.facts.Ambient.
func (c converter) importsUser(ast antlr.ParserRuleContext) bool {
	prog, ok := ast.(parser.IProgramContext)
	return ok && slices.ContainsFunc(
		parser.Imports(prog),
		func(e parser.ImportEntry) bool {
			head, _, _ := strings.Cut(e.Path, ".")
			return !slices.ContainsFunc(c.facts.Ambient, func(s *symbol.Symbol) bool {
				return s.Kind == symbol.KindModule && s.Name == head
			})
		},
	)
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

// setsAuthority reports whether sym is the function that sets a level.
func setsAuthority(sym *symbol.Symbol) bool {
	return sym.Name == setAuthority && !sym.UserDefined && sym.AST == nil
}

// timeOfCall matches the text before the argument of time.of.
var timeOfCall = regexp.MustCompile(`(\w+)\s*\.\s*of\s*\(\s*(?:channel\s*=\s*)?$`)

// argument returns the role of ref, which is not the target of a write.
func (s *source) argument(ref text.Reference) role {
	before := string(s.runes[:ref.Start])
	if m := timeOfCall.FindStringSubmatch(before); m != nil && m[1] == s.time {
		return roleTimeOf
	}
	return roleRead
}

// roles is what the parse tree of a text says about its names.
type roles struct {
	// sites holds the uses that are not plain reads, by the rune offset of the name.
	sites map[int]site
	// calls are the calls that are nodes of a flow and take inputs.
	calls []parser.IFunctionContext
	// invoked are the names of the functions that an expression calls.
	invoked set.Set[string]
	// entered are the names that are nodes of flows.
	entered set.Set[string]
	// def is the default level of the authority block, or nil with none.
	def *int
}

func newRoles() *roles {
	return &roles{
		sites:   make(map[int]site),
		invoked: make(set.Set[string]),
		entered: make(set.Set[string]),
	}
}

// name returns the name that text, which roles took from a flow, holds.
func (*roles) name(text string) parser.Name {
	if strings.HasPrefix(text, "'") {
		return parser.QuotedName(text)
	}
	head, tail, _ := strings.Cut(text, ".")
	return parser.Name{Head: head, Tail: tail}
}

func (r *roles) walk(tree antlr.Tree) {
	switch n := tree.(type) {
	case parser.IAssignmentContext:
		r.sites[n.GetStart().GetStart()] = site{role: roleWrite}
	case parser.IStatementContext:
		if _, target, ok := parser.ChannelWrite(n); ok {
			r.sites[target.GetStart().GetStart()] = site{role: roleWrite}
		}
	case parser.IAuthorityEntryContext:
		if name := parser.AuthorityEntryName(n); name.Head != "" {
			start := n.GetStart().GetStart()
			r.sites[start] = site{
				role:  roleAuthority,
				start: start,
				end:   n.GetStop().GetStop() + 1,
			}
		} else if n.INTEGER_LITERAL() != nil {
			r.def = new(levelOf(n.INTEGER_LITERAL().GetText()).lo)
		}
	case parser.IAuthorityBlockContext:
		if n.INTEGER_LITERAL() != nil {
			r.def = new(levelOf(n.INTEGER_LITERAL().GetText()).lo)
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
	case parser.IFlowNodeContext:
		if id := n.Identifier(); id != nil {
			r.entered.Add(id.GetText())
		}
	case parser.IFunctionContext:
		r.inputs(n)
	case parser.IPostfixExpressionContext:
		if len(n.AllFunctionCallSuffix()) > 0 {
			r.invoked.Add(n.PrimaryExpression().GetText())
		}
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
func (r *roles) inputs(fn parser.IFunctionContext) {
	values := fn.InputValues()
	if values == nil {
		return
	}
	r.calls = append(r.calls, fn)
	callee := r.callee(fn)
	if named := values.NamedInputValues(); named != nil {
		for _, v := range named.AllNamedInputValue() {
			if e := v.Expression(); e != nil {
				r.sites[e.GetStart().GetStart()] = site{
					callee: callee, param: v.IDENTIFIER().GetText(),
				}
			}
		}
	}
	if anonymous := values.AnonymousInputValues(); anonymous != nil {
		for i, e := range anonymous.AllExpression() {
			r.sites[e.GetStart().GetStart()] = site{callee: callee, index: i}
		}
	}
}

// callee returns the name that fn calls.
func (r *roles) callee(fn parser.IFunctionContext) parser.Name {
	if q := fn.QualifiedIdentifier(); q != nil {
		return r.name(q.GetText())
	}
	if id := fn.IDENTIFIER(); id != nil {
		return parser.Name{Head: id.GetText()}
	}
	return parser.Name{}
}

// sink marks the last node of a flow, which writes the channel that it names.
func (r *roles) sink(node parser.IFlowNodeContext, from string) {
	if id := node.Identifier(); id != nil {
		r.sites[id.GetStart().GetStart()] = site{role: roleWrite, from: from}
	}
}

// change is the edits of one use, with what they do for the result.
type change struct {
	edits []text.Edit
	site  site
	plan  plan
	// reads is true when the edit replaces a read.
	reads bool
	// others are the other uses that the edits replace.
	others []site
}

// conversion is the change of one text.
type conversion struct {
	*source
	plans   map[channel.Key]plan
	levels  authority
	res     *Result
	changes []change
}

// rewritten is a text with its changes.
type rewritten struct {
	out   string
	edits []text.Edit
	// head is the import at the top of out, or "" with none.
	head string
}

// convert returns the text of s with the changes of plans, and adds to res what it
// changed and what stays. The sites it adds are places in the text of s before the
// changes.
func (c converter) convert(
	ctx context.Context,
	s *source,
	plans map[channel.Key]plan,
	levels authority,
	res *Result,
) (rewritten, error) {
	conv := conversion{source: s, plans: plans, levels: levels, res: res}
	if err := conv.names(ctx, c.names); err != nil {
		return rewritten{}, err
	}
	conv.settleCalls()
	conv.settleEntries()
	conv.warnImports()
	good, err := c.good(ctx, s, conv.changes)
	if err != nil {
		return rewritten{}, err
	}
	var kept []change
	for i, ch := range conv.changes {
		if ch.reads {
			for _, st := range slices.Concat(ch.others, []site{ch.site}) {
				if p := plans[st.key]; good[i] {
					res.Reads = append(res.Reads, Read{
						Site: s.at(st), Channel: p.channel, Source: p.source,
					})
				} else {
					conv.stop(st, p, nil)
				}
			}
		}
		if good[i] {
			kept = append(kept, ch)
		} else if !ch.reads {
			conv.stop(ch.site, ch.plan, nil)
		}
	}
	out, edits, head := s.rewrite(kept)
	return rewritten{out: out, edits: edits, head: head}, nil
}

// names changes the uses that take another name or time.of. It leaves the levels, which
// settleCalls and settleEntries change, unless they go to the extra channel.
func (c *conversion) names(ctx context.Context, resolver symbol.Resolver) error {
	done := make(set.Set[*symbol.Symbol])
	for _, st := range c.sites {
		p, ok := c.plans[st.key]
		if !ok || (st.setsLevel() && !p.extra) {
			continue
		}
		if st.role == roleRead && st.input != nil && !p.stays(true) {
			if done.Contains(st.input) {
				continue
			}
			done.Add(st.input)
			if err := c.retype(ctx, resolver, st.input); err != nil {
				return err
			}
			continue
		}
		edit, ok := c.edit(st, p)
		ok = ok && (!st.taken || st.role != roleRead)
		reads := st.role == roleRead || st.role == roleTimeOf
		if p.stays(reads) {
			if reads {
				c.res.Stays = append(
					c.res.Stays,
					Stop{Site: c.at(st), Channel: p.channel},
				)
			}
			if p.channel.Extra == "" {
				continue
			}
			edit, ok = st.ref.Edit(p.channel.Extra, st.scope.Captures)
			reads = false
		}
		switch {
		case ok:
			c.changes = append(c.changes, change{
				edits: []text.Edit{edit},
				site:  st,
				plan:  p,
				reads: reads,
			})
		case st.role == roleWrite || p.indirect:
			c.stop(st, p, p.writes)
		default:
			c.stop(st, p, nil)
		}
	}
	return nil
}

// retype gives in, an input that takes a retired channel, the data channel in place of
// it: each call names the data channel, in gets its data type, and each read of in
// becomes time.of. The calls stay when one of them gives in another data type or a
// channel that does not go, or when the function writes in.
func (c *conversion) retype(
	ctx context.Context, resolver symbol.Resolver, in *symbol.Symbol,
) error {
	calls := lo.Filter(c.sites, func(st site, _ int) bool { return st.input == in })
	edits, err := c.retyped(ctx, resolver, in, calls)
	if err != nil {
		return err
	}
	calls = lo.Filter(calls, func(st site, _ int) bool {
		p, ok := c.plans[st.key]
		return ok && !p.stays(true)
	})
	if edits == nil {
		for _, st := range calls {
			p := c.plans[st.key]
			c.stop(st, p, p.writes)
		}
		return nil
	}
	last := len(calls) - 1
	c.changes = append(c.changes, change{
		edits:  edits,
		site:   calls[last],
		plan:   c.plans[calls[last].key],
		reads:  true,
		others: calls[:last],
	})
	return nil
}

// retyped returns the edits of retype for calls, which are all that give in a channel,
// or nil when the calls stay, also when one of them gives in a channel that stays.
func (c *conversion) retyped(
	ctx context.Context,
	resolver symbol.Resolver,
	in *symbol.Symbol,
	calls []site,
) ([]text.Edit, error) {
	decl, ok := in.AST.(parser.IInputContext)
	if !ok || c.invoked.Contains(in.Parent.Name) {
		return nil, nil
	}
	var (
		dataType string
		edits    []text.Edit
	)
	for _, st := range calls {
		p, ok := c.plans[st.key]
		if !ok || p.indirect || p.stays(true) {
			return nil, nil
		}
		source, err := resolver.Resolve(ctx, p.source.Path)
		if err != nil {
			return nil, err
		}
		edit, ok := st.ref.Edit(p.source.Path, st.scope.Captures)
		if !ok || (dataType != "" && source.Type.String() != dataType) {
			return nil, nil
		}
		dataType, edits = source.Type.String(), append(edits, edit)
	}
	edits = append(edits, text.Edit{
		Start: decl.Type_().GetStart().GetStart(),
		End:   decl.Type_().GetStop().GetStop() + 1,
		Text:  dataType,
	})
	for _, st := range c.inputs[in] {
		if st.role == roleTimeOf || st.ref.Start == decl.GetStart().GetStart() {
			continue
		}
		edit, ok := st.ref.Replace(c.module() + ".of(" + in.Name + ")")
		if !ok || st.role != roleRead {
			return nil, nil
		}
		edits = append(edits, edit)
	}
	return edits, nil
}

// stop adds to the result that st stays.
func (c *conversion) stop(st site, p plan, writes []Write) {
	s := Stop{
		Site:    c.at(st),
		Channel: p.channel,
		Input:   st.taken && len(writes) == 0,
		Writes:  writes,
		Source:  p.source,
	}
	if st.setsLevel() {
		s.Authority = p.levels.users
	}
	c.res.Stops = append(c.res.Stops, s)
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
	case roleWrite, roleAuthority, roleCommand:
		if !p.extra {
			return text.Edit{}, false
		}
		return st.ref.Edit(p.channel.Extra, st.scope.Captures)
	case roleTimeOf:
		if p.indirect {
			return text.Edit{}, false
		}
		return st.ref.Edit(p.source.Path, st.scope.Captures)
	case roleRead:
	default:
	}
	if p.indirect {
		return text.Edit{}, false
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

func blank(r rune) bool { return r == ' ' || r == '\t' }

// line returns the runes from start to end with the blank runes around them, and
// whether their lines hold nothing else.
func (s *source) line(start, end int) (int, int, bool) {
	for start > 0 && blank(s.runes[start-1]) {
		start--
	}
	for end < len(s.runes) && blank(s.runes[end]) {
		end++
	}
	return start, end, (start == 0 || s.runes[start-1] == '\n') &&
		(end == len(s.runes) || s.runes[end] == '\n')
}

// removal returns the edit that removes the runes from start to end, with their lines
// when those hold nothing else.
func (s *source) removal(start, end int) text.Edit {
	from, to, alone := s.line(start, end)
	if !alone {
		if to < len(s.runes) && s.runes[to] == ')' {
			return text.Edit{Start: from, End: to}
		}
		return text.Edit{Start: start, End: to}
	}
	if to < len(s.runes) {
		to++
	}
	return text.Edit{Start: from, End: to}
}

// apply returns the text of s with changes, and the import that they need.
func (s *source) apply(changes []change) string {
	out, _, _ := s.rewrite(changes)
	return out
}

// rewrite returns the text of s with changes, the edits of changes, and the import at
// the top of the text, or "" with none.
func (s *source) rewrite(
	changes []change,
) (out string, edits []text.Edit, head string) {
	edits = make([]text.Edit, 0, len(changes))
	calls := false
	for _, ch := range changes {
		edits = append(edits, ch.edits...)
		calls = calls || ch.reads && ch.site.role == roleRead
	}
	out = text.Rewrite(s.src.Text, edits)
	if s.time != "" || !calls {
		return out, edits, ""
	}
	head = "import " + timeModule + "\n"
	if !strings.HasPrefix(out, "import") {
		head += "\n"
	}
	return head + out, edits, head
}

// move puts each site of res that is a place in the text of s at its place in r.out.
// Call it once for each text, after all texts are converted.
func (s *source) move(res *Result, r rewritten) {
	starts := lineStarts(s.runes)
	outRunes := []rune(r.out)
	outStarts := lineStarts(outRunes)
	at := func(site *Site) {
		if site.Source != s.index || site.Line < 1 || site.Line > len(starts) {
			return
		}
		old := starts[site.Line-1] + site.Column
		moved := old + utf8.RuneCountInString(r.head)
		for _, e := range r.edits {
			if e.End <= old && e.Start < old {
				moved += utf8.RuneCountInString(e.Text) - (e.End - e.Start)
			}
		}
		line, _ := slices.BinarySearch(outStarts, moved+1)
		site.Line, site.Column = line, moved-outStarts[line-1]
	}
	for i := range res.Reads {
		at(&res.Reads[i].Site)
	}
	for i := range res.Stops {
		at(&res.Stops[i].Site)
	}
	for i := range res.Stays {
		at(&res.Stays[i].Site)
	}
	for i := range res.Limits {
		at(&res.Limits[i].Site)
	}
}

// lineStarts returns the offset of the first rune of each line of runes.
func lineStarts(runes []rune) []int {
	starts := []int{0}
	for i, r := range runes {
		if r == '\n' {
			starts = append(starts, i+1)
		}
	}
	return starts
}

// good reports which of changes keep the text of s free of new errors. It analyzes the
// text with all of them, and with each alone only when the first shows a new error.
// None is good when those that are good alone still show one together.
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
	if all {
		for i := range good {
			good[i] = true
		}
		return good, nil
	}
	for i := range changes {
		if good[i], err = clean(changes[i : i+1]); err != nil {
			return nil, err
		}
	}
	kept := lo.Filter(changes, func(_ change, i int) bool { return good[i] })
	if all, err = clean(kept); err != nil {
		return nil, err
	}
	if !all {
		clear(good)
	}
	return good, nil
}
