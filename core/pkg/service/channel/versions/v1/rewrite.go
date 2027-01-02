// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v1

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/analyzer"
	"github.com/synnaxlabs/arc/analyzer/authority"
	"github.com/synnaxlabs/arc/analyzer/codes"
	acontext "github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/analyzer/expression"
	"github.com/synnaxlabs/arc/analyzer/statement"
	"github.com/synnaxlabs/arc/literal"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	resource "github.com/synnaxlabs/synnax/pkg/service/resource/versions/v0"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// TextChannel is a channel as the text passes read it.
type TextChannel struct {
	Name     string
	DataType telem.DataType
}

// Renames is how text that a v0.62 Core stored reads each channel name, and the new
// name of each channel that the upgrade renamed (TextRename).
type Renames struct {
	bound    map[string]binding
	channels map[Key]TextChannel
	// after holds the key of each renamed channel by its new name.
	after map[string]Key
	// given holds each name that the upgrade gave a channel, for a DashRename.
	given []string
	// paths holds the path of each channel in a folder, for a PathRename.
	paths map[Key]string
	// independent is true for a PathRename: Rewrite keeps only a captured reference
	// and writes the others.
	independent bool
}

// binding is the channel that a name in v0.62 text reads after the upgrade.
type binding struct {
	key     Key
	renamed bool
}

var _ symbol.Resolver = (*Renames)(nil)

// Rename returns the new name of the channel that name reads in v0.62 text, and false
// when the upgrade did not rename that channel.
func (r *Renames) Rename(name string) (string, bool) {
	b, ok := r.bound[name]
	if !ok || !b.renamed {
		return "", false
	}
	return r.channels[b.key].Name, true
}

// Resolve implements symbol.Resolver. A name resolves to the channel that it reads in
// v0.62 text.
func (r *Renames) Resolve(_ context.Context, name string) (*symbol.Symbol, error) {
	b, ok := r.bound[name]
	if !ok {
		return nil, errors.Wrapf(query.ErrNotFound, "channel %q", name)
	}
	return r.symbol(name, b.key), nil
}

// ResolveKey implements symbol.Resolver. The symbol has the name that the channel has
// after the upgrade.
func (r *Renames) ResolveKey(_ context.Context, key uint32) (*symbol.Symbol, error) {
	ch, ok := r.channels[Key(key)]
	if !ok {
		return nil, errors.Wrapf(query.ErrNotFound, "channel %d", key)
	}
	return r.symbol(ch.Name, Key(key)), nil
}

// symbol returns the channel symbol of key under name.
func (r *Renames) symbol(name string, key Key) *symbol.Symbol {
	return &symbol.Symbol{
		Name: name,
		Kind: symbol.KindChannel,
		Type: types.Chan(types.FromTelem(r.channels[key].DataType)),
		ID:   int(key),
	}
}

// Search implements symbol.Resolver. It finds nothing, since no pass completes names.
func (r *Renames) Search(context.Context, string) ([]*symbol.Symbol, error) {
	return nil, nil
}

// Form is how a v0.62 Core parsed a stored text.
type Form uint8

const (
	// FormCalculation is the expression of a calculated channel, parsed as the body of
	// a function.
	FormCalculation Form = iota + 1
	// FormBody is the body of a graph function, with the inputs and outputs of the
	// function bound.
	FormBody
	// FormProgram is the text of an automation.
	FormProgram
	// FormModule is the text of a module, analyzed under the module rules.
	FormModule
)

// Source is a text that a v0.62 Core stored, and how it parsed it.
type Source struct {
	Text string
	Form Form
	// Function, Inputs, and Outputs are the key and the params of the graph function of
	// a FormBody text. Functions are every function of its graph in order, and Index
	// the position of that function in them. With no Functions, the graph holds that
	// function alone.
	Function        string
	Inputs, Outputs types.Params
	Functions       []GraphFunction
	Index           int
}

// GraphFunction is a function of the graph of a FormBody text.
type GraphFunction struct {
	Key string
	// Bodiless is true when the function has no body yet, which a v0.62 Core declared
	// with no source.
	Bodiless bool
}

// Reference is a bare identifier or a quoted name in stored text that reads the old
// name of a renamed channel. A key, a unit, and the name of a declaration are not
// references.
type Reference struct {
	// Name is the old name, and NewName the new name of the channel.
	Name, NewName string
	// Quoted is true when Name has quotes, or when a symbol of the text takes NewName
	// there, so that only quotes name the channel.
	Quoted bool
	// Line counts from 1, and Column counts characters from 0.
	Line, Column int
	// Binding is the kind of the symbol that Name resolves to at the reference. Bound
	// is false when it resolves to none, or the text does not parse or bind.
	Binding symbol.Kind
	Bound   bool
	// Captured is true when the reference reads the channel, but a symbol that the text
	// declares takes the old name there: in the scopes that the analyzer has bound when
	// it reads the reference, or in the finished scopes. The channel of an alias
	// outside a function is not captured.
	Captured bool
	// Kept is true when the rewrite left the reference on the old name although it may
	// read the channel: the text does not parse or bind, a reference of it is captured,
	// the raw format string around the reference cannot hold the new name, or the
	// reference is Beside.
	Kept bool
	// Beside is true when the rewrite could write the reference, but OldNames holds
	// Name, or the rewrite kept another reference of Name in the texts of the holder.
	// With only some of them written, the holder would read the channel, and a compile
	// could not tell that the others read another one.
	Beside bool
	// Dash is set on a name with a '-' that the upgrade warns about (Dashes), and empty
	// on any other reference.
	Dash Dash
}

// Result is what a rewrite made of a stored text.
type Result struct {
	// Text is the rewritten text. A kept reference keeps its stored text.
	Text string
	// Parsed is false when the text does not parse, or a v0.62 Core could not bind it.
	Parsed bool
	// References are the references of the text, in order. When the text does not
	// parse or bind, they are each bare identifier and quoted name that holds the old
	// name of a renamed channel.
	References []Reference
	// Casts are the casts that the upgrade warns about (Casts), in order.
	Casts []Cast
}

// TextRewriter rewrites the texts of one holder, such as the bodies of one graph.
type TextRewriter interface {
	// RewriteAll returns what the rewrite makes of each of srcs, in order.
	RewriteAll(ctx context.Context, srcs []Source) ([]Result, error)
}

// Rewriter writes the new name of each renamed channel into text that a v0.62 Core
// stored.
type Rewriter struct {
	// Renames binds each name of v0.62 text to one channel.
	Renames *Renames
	// Config lexes and parses the text. A parse always has free lines, as in v0.62.
	Config parser.Config
	// Ambient holds the global symbols beside the channels.
	Ambient []*symbol.Symbol
	// Modules resolves the modules that Ambient does not hold. May be nil.
	Modules symbol.ModuleResolver
	// OldNames holds each name that a PathRename keeps in every text, since the name no
	// longer binds the channel that the text read (StagedOldNames).
	OldNames set.Set[string]
}

// RewriteAll rewrites the text of each of srcs, the texts of one holder, as Rewrite
// does. For a PathRename, all of them keep a name that one of them keeps.
func (w Rewriter) RewriteAll(ctx context.Context, srcs []Source) ([]Result, error) {
	results, kept := make([]Result, len(srcs)), make(set.Set[string])
	for i, src := range srcs {
		res, err := w.Rewrite(ctx, src)
		if err != nil {
			return nil, err
		}
		results[i] = res
		for _, r := range res.References {
			if r.Kept {
				kept.Add(r.Name)
			}
		}
	}
	if !w.Renames.independent || len(kept) == 0 {
		return results, nil
	}
	for i, src := range srcs {
		if !slices.ContainsFunc(results[i].References, func(r Reference) bool {
			return !r.Kept && kept.Contains(r.Name)
		}) {
			continue
		}
		res, err := w.rewrite(ctx, src, kept)
		if err != nil {
			return nil, err
		}
		results[i] = res
	}
	return results, nil
}

// Rewrite rewrites the text of src: each bare identifier and quoted name that reads a
// renamed channel becomes the text that names the channel, in quotes where Arc needs
// them. An identifier reads the channel when the analyzer reads it as a name, and the
// channel takes it both in the scopes that the analyzer has bound at that point and in
// the finished scopes that the compiler reads. A quoted name always reads the channel.
// A key, a unit, and the head or a member of a qualified name are never references.
// When src does not parse or bind, or a symbol that the text declares takes the old
// name at a reference, Rewrite leaves the text unchanged and marks each reference that
// it could not write as kept. For a PathRename, Rewrite keeps only each captured
// reference and each name in OldNames, and writes the others. It also keeps each
// reference whose new text the raw format string around it cannot hold. It keeps all
// references of a name, or none.
func (w Rewriter) Rewrite(ctx context.Context, src Source) (Result, error) {
	return w.rewrite(ctx, src, w.OldNames)
}

// rewrite rewrites the text of src as Rewrite does, and for a PathRename keeps each
// reference with a name in held.
func (w Rewriter) rewrite(
	ctx context.Context,
	src Source,
	held set.Set[string],
) (Result, error) {
	candidates, spans := w.find(src.Text, w.Renames.Rename)
	base, parsed, err := w.parse(ctx, src, src.Text, names{renames: w.Renames})
	if err != nil {
		return Result{}, err
	}
	res := Result{Text: src.Text, Parsed: parsed}
	if len(candidates) == 0 {
		return res, nil
	}
	if !parsed {
		for i := range candidates {
			candidates[i].Kept = true
		}
		res.References = candidates
		return res, nil
	}
	base.analyze()
	var (
		written, bareSpans []span
		captured           bool
		bare               []Reference
	)
	for i, r := range candidates {
		if !r.Quoted {
			bare, bareSpans = append(bare, r), append(bareSpans, spans[i])
		}
	}
	reads, err := w.readsOf(ctx, src, bare, bareSpans)
	if err != nil {
		return Result{}, err
	}
	for i, r := range candidates {
		if r.Quoted {
			r.Binding, r.Bound = symbol.KindChannel, true
		} else {
			got := reads[0]
			reads = reads[1:]
			if len(got) == 0 {
				continue
			}
			if r, err = bind(ctx, base, r, got); err != nil {
				return Result{}, err
			}
		}
		res.References = append(res.References, r)
		written = append(written, spans[i])
		captured = captured || r.Captured
	}
	if captured && !w.Renames.independent {
		for i, r := range res.References {
			res.References[i].Kept = r.Bound && r.Binding == symbol.KindChannel
		}
		return res, nil
	}
	res.Text = write(src.Text, res.References, written, held)
	return res, nil
}

// write returns text with the text that names each channel in place of each of refs
// that reads it, at its span in spans. It keeps each of refs that is captured, or whose
// new text the raw format string around it cannot hold, and each other of refs with the
// name of one that it keeps, or with a name in held.
func write(
	text string,
	refs []Reference,
	spans []span,
	held set.Set[string],
) string {
	names, kept := make([]string, len(refs)), make(set.Set[string])
	for i, r := range refs {
		if !r.Bound || r.Binding != symbol.KindChannel {
			continue
		}
		name, ok := spans[i].escape(parser.ChannelText(
			r.NewName,
			func(string) bool { return r.Quoted },
		))
		if r.Captured || !ok {
			refs[i].Kept = true
			kept.Add(r.Name)
			continue
		}
		names[i] = name
	}
	var b strings.Builder
	last := 0
	for i, r := range refs {
		if names[i] == "" {
			continue
		}
		if kept.Contains(r.Name) || held.Contains(r.Name) {
			refs[i].Kept, refs[i].Beside = true, true
			continue
		}
		b.WriteString(text[last:spans[i].start])
		b.WriteString(names[i])
		last = spans[i].end
	}
	b.WriteString(text[last:])
	return b.String()
}

// span is the byte range [start, end) of a reference in a text.
type span struct {
	start, end int
	// escape returns an expression as the text holds it at the span, and false when the
	// raw format string around the span cannot hold it.
	escape func(expr string) (string, bool)
}

// find returns each bare identifier and quoted name of text whose name rename gives a
// new name, and the span of each.
func (w Rewriter) find(
	text string,
	rename func(name string) (string, bool),
) ([]Reference, []span) {
	var (
		refs  []Reference
		spans []span
	)
	identifiers(text, w.Config, func(id identifier) {
		to, ok := rename(id.name)
		if !ok || id.member {
			return
		}
		line, column := position(text, id.start)
		refs = append(refs, Reference{
			Name:    id.name,
			NewName: to,
			Quoted:  id.quoted,
			Line:    line,
			Column:  column,
		})
		spans = append(spans, id.span)
	})
	return refs, spans
}

// read is how the analyzer read a reference once: the symbols that the old and the new
// name of its channel took in the scopes bound at that point, or nil for none.
type read struct{ old, new *symbol.Symbol }

// reads returns each read of r, the reference at sp in the text of src, by the
// analyzer. It analyzes the text with a probe, a name that no symbol of the text holds,
// in place of r, and looks up both names each time that the analyzer resolves the
// probe. It returns no reads when the analyzer does not read r as a name, such as a key
// or a unit, or when r is the name of a declaration.
func (w Rewriter) reads(
	ctx context.Context,
	src Source,
	sp span,
	r Reference,
) ([]read, error) {
	var (
		p       parsed
		reads   []read
		readErr error
	)
	pr := &probe{name: probeName(src.Text), old: r.Name}
	pr.read = func(ctx context.Context) {
		at := symbol.ScopeAt(p.scope, r.Line, p.column(r))
		old, err := lookup(ctx, at, r.Name)
		if err != nil {
			readErr = err
			return
		}
		renamed, err := lookup(ctx, at, r.NewName)
		if err != nil {
			readErr = err
			return
		}
		reads = append(reads, read{old: old, new: renamed})
	}
	probed := src.Text[:sp.start] + pr.name + src.Text[sp.end:]
	p, parsed, err := w.parse(
		ctx,
		src,
		probed,
		names{renames: w.Renames, probes: map[string]*probe{pr.name: pr}},
	)
	if err != nil || !parsed {
		return nil, err
	}
	p.analyze()
	if readErr != nil {
		return nil, readErr
	}
	if declares(p.scope, pr.name) {
		return nil, nil
	}
	return reads, nil
}

// readsOf returns the reads of each of candidates, at spans in the text of src, as
// reads does for one: none for a declaration. For several candidates, one analysis with
// each probed finds the declarations. Each further analysis probes the other candidates
// of one group, which holds at most one candidate of each line, so that each probe
// keeps the column of its reference. A lone candidate, or a probed text that does not
// parse, falls back to reads.
func (w Rewriter) readsOf(
	ctx context.Context,
	src Source,
	candidates []Reference,
	spans []span,
) ([][]read, error) {
	out := make([][]read, len(candidates))
	var (
		declared []bool
		ok       bool
		err      error
	)
	if len(candidates) > 1 {
		if declared, ok, err = w.declarations(ctx, src, candidates, spans); err != nil {
			return nil, err
		}
	}
	if !ok {
		for i, r := range candidates {
			if out[i], err = w.reads(ctx, src, spans[i], r); err != nil {
				return nil, err
			}
		}
		return out, nil
	}
	for _, group := range lineGroups(candidates, declared) {
		got, ok, err := w.groupReads(ctx, src, candidates, spans, group)
		if err != nil {
			return nil, err
		}
		for j, i := range group {
			if ok {
				out[i] = got[j]
			} else if out[i], err = w.reads(ctx, src, spans[i], candidates[i]); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// declarations reports which of candidates, at spans in the text of src, the text
// declares, from one analysis with a probe in place of each. It reports false when the
// probed text does not parse.
func (w Rewriter) declarations(
	ctx context.Context,
	src Source,
	candidates []Reference,
	spans []span,
) ([]bool, bool, error) {
	all := make([]int, len(candidates))
	for i := range all {
		all[i] = i
	}
	probed, probes := probeAll(src.Text, candidates, spans, all, nil)
	p, parsed, err := w.parse(
		ctx,
		src,
		probed,
		names{renames: w.Renames, probes: probes},
	)
	if err != nil || !parsed {
		return nil, false, err
	}
	p.analyze()
	declared := make([]bool, len(candidates))
	for name, pr := range probes {
		declared[pr.index] = declares(p.scope, name)
	}
	return declared, true, nil
}

// groupReads returns the reads of each candidate of group, from one analysis with a
// probe in place of each. It reports false when the probed text does not parse.
func (w Rewriter) groupReads(
	ctx context.Context,
	src Source,
	candidates []Reference,
	spans []span,
	group []int,
) ([][]read, bool, error) {
	var (
		p       parsed
		readErr error
		got     = make([][]read, len(group))
	)
	onRead := func(j int) func(context.Context) {
		r := candidates[group[j]]
		return func(ctx context.Context) {
			at := symbol.ScopeAt(p.scope, r.Line, p.column(r))
			old, err := lookup(ctx, at, r.Name)
			if err != nil {
				readErr = err
				return
			}
			renamed, err := lookup(ctx, at, r.NewName)
			if err != nil {
				readErr = err
				return
			}
			got[j] = append(got[j], read{old: old, new: renamed})
		}
	}
	probed, probes := probeAll(src.Text, candidates, spans, group, onRead)
	p, parsed, err := w.parse(
		ctx,
		src,
		probed,
		names{renames: w.Renames, probes: probes},
	)
	if err != nil || !parsed {
		return nil, false, err
	}
	p.analyze()
	if readErr != nil {
		return nil, false, readErr
	}
	return got, true, nil
}

// probeAll returns text with a probe in place of each candidate at the positions in
// group, and the probes by name. onRead, when not nil, returns what the probe of the
// jth candidate of group calls each time that the analysis resolves it.
func probeAll(
	text string,
	candidates []Reference,
	spans []span,
	group []int,
	onRead func(j int) func(context.Context),
) (string, map[string]*probe) {
	base := probeName(text)
	probes := make(map[string]*probe, len(group))
	var b strings.Builder
	last := 0
	for j, i := range group {
		pr := &probe{name: base + strconv.Itoa(j), old: candidates[i].Name, index: i}
		pr.read = func(context.Context) {}
		if onRead != nil {
			pr.read = onRead(j)
		}
		probes[pr.name] = pr
		b.WriteString(text[last:spans[i].start])
		b.WriteString(pr.name)
		last = spans[i].end
	}
	b.WriteString(text[last:])
	return b.String(), probes
}

// lineGroups returns the positions in candidates of each one that is not declared, in
// groups that each hold at most one candidate of a line, in order.
func lineGroups(candidates []Reference, declared []bool) [][]int {
	var (
		groups [][]int
		onLine = make(map[int]int)
	)
	for i, c := range candidates {
		if declared[i] {
			continue
		}
		k := onLine[c.Line]
		onLine[c.Line] = k + 1
		if k == len(groups) {
			groups = append(groups, nil)
		}
		groups[k] = append(groups[k], i)
	}
	return groups
}

// declares reports whether a symbol in the scopes under scope holds name.
func declares(scope *symbol.Symbol, name string) bool {
	return slices.ContainsFunc(scope.Children(), func(child *symbol.Symbol) bool {
		return child.Name == name || declares(child, name)
	})
}

// bind returns r with how the channel reads it, given reads, each read of r by the
// analyzer, and base, the analyzed text. r reads the channel when the channel takes the
// old name in each read and in the finished scope at r. It is captured when the channel
// takes the old name in only some of them, unless r names the channel of an alias. It
// is quoted when a symbol other than the channel takes the new name in any of them.
func bind(
	ctx context.Context,
	base parsed,
	r Reference,
	reads []read,
) (Reference, error) {
	at := symbol.ScopeAt(base.scope, r.Line, base.column(r))
	old, err := lookup(ctx, at, r.Name)
	if err != nil {
		return Reference{}, err
	}
	all, some := isChannel(old), isChannel(old)
	r.Quoted = at.Captures(r.NewName)
	for _, rd := range reads {
		all = all && isChannel(rd.old)
		some = some || isChannel(rd.old)
		r.Quoted = r.Quoted || rd.new != nil && !isChannel(rd.new)
	}
	if !some {
		if old != nil {
			r.Binding, r.Bound = old.Kind, true
		}
		return r, nil
	}
	r.Binding, r.Bound = symbol.KindChannel, true
	r.Captured = !all && !aliased(at, r.Line, base.column(r))
	return r, nil
}

// aliased reports whether the name at line and column is the channel of an alias that
// text outside a function declares, given at, the deepest scope there. The analyzer
// binds such an alias to the channel, so a later symbol of the name does not take it,
// as it does in a function.
func aliased(at *symbol.Symbol, line, column int) bool {
	decl, ok := at.AST.(parser.ILocalVariableContext)
	if !ok || at.SourceID == nil || decl.Expression() == nil {
		return false
	}
	if _, err := at.ClosestAncestorOfKind(symbol.KindFunction); err == nil {
		return false
	}
	start := decl.Expression().GetStart()
	return start.GetLine() == line && start.GetColumn() == column
}

func isChannel(sym *symbol.Symbol) bool {
	return sym != nil && sym.Kind == symbol.KindChannel
}

// lookup returns the symbol that name takes in the scopes of at, or nil when none
// holds it.
func lookup(
	ctx context.Context,
	at *symbol.Symbol,
	name string,
) (*symbol.Symbol, error) {
	sym, err := at.Resolve(ctx, name, symbol.WithoutUsageTracking)
	if _, undefined := errors.AsType[*symbol.UndefinedSymbolError](err); undefined {
		return nil, nil
	}
	return sym, err
}

// probeName returns a name that text does not hold.
func probeName(text string) string {
	name := "sy_probe"
	for strings.Contains(text, name) {
		name += "_"
	}
	return name
}

// names resolves the names of a text as the text passes read them: each v0.62 name to
// the channel that it reads (Renames), and the new name of each renamed channel to that
// channel.
type names struct {
	renames *Renames
	// probes stand in for references, by name.
	probes map[string]*probe
}

var _ symbol.Resolver = names{}

// probe is a name that stands in for one reference of the old name of a channel, the
// candidate at index, and read is called each time that the analysis resolves it.
type probe struct {
	name, old string
	index     int
	read      func(context.Context)
}

// Resolve implements symbol.Resolver.
func (n names) Resolve(ctx context.Context, name string) (*symbol.Symbol, error) {
	if pr, ok := n.probes[name]; ok {
		pr.read(ctx)
		name = pr.old
	}
	sym, err := n.renames.Resolve(ctx, name)
	if !errors.Is(err, query.ErrNotFound) {
		return sym, err
	}
	if key, ok := n.renames.after[name]; ok {
		return n.renames.symbol(name, key), nil
	}
	return nil, err
}

// ResolveKey implements symbol.Resolver, as Renames.ResolveKey does.
func (n names) ResolveKey(ctx context.Context, key uint32) (*symbol.Symbol, error) {
	return n.renames.ResolveKey(ctx, key)
}

// Search implements symbol.Resolver. It finds nothing, since no pass completes names.
func (names) Search(context.Context, string) ([]*symbol.Symbol, error) {
	return nil, nil
}

// identifier is a bare identifier or a quoted name in a text.
type identifier struct {
	span
	name string
	// quoted is true when the name has quotes in the text.
	quoted bool
	// member is true for the head and each member of a qualified name.
	member bool
	// qualified is true for a member of a qualified name, but not for its head.
	qualified bool
	// reserved is true for the word struct where a v0.62 Core read it as a name.
	reserved bool
	// callee is true where the text calls the name.
	callee bool
	// label says whether the name is a label, not a name in scope.
	label label
}

// label is how an identifier names an input or an output of a function.
type label uint8

const (
	// labelNone is an identifier that is no label.
	labelNone label = iota
	// labelLocal names an input in a call, as in f(x=1), or an output in a routing
	// table.
	labelLocal
	// labelMember is labelLocal for a member of a module, as in lib.f(x=1).
	labelMember
)

// labels finds the labels among the tokens of a text, given each in order.
type labels struct {
	code []antlr.Token
	// open holds the position of each bracket that is not closed.
	open []int
	// pairs holds the position of the bracket that each bracket closes.
	pairs map[int]int
}

// next reads the token at i and returns what label it is.
func (l *labels) next(i int) label {
	switch l.kind(i) {
	case parser.ArcLexerLPAREN, parser.ArcLexerLBRACE, parser.ArcLexerLBRACKET:
		l.open = append(l.open, i)
	case parser.ArcLexerRPAREN, parser.ArcLexerRBRACE, parser.ArcLexerRBRACKET:
		if last := len(l.open) - 1; last >= 0 {
			l.pairs[i], l.open = l.open[last], l.open[:last]
		}
	case parser.ArcLexerIDENTIFIER:
		if len(l.open) == 0 {
			return labelNone
		}
		open := l.open[len(l.open)-1]
		before, after := l.kind(i-1), l.kind(i+1)
		first := i-1 == open || before == parser.ArcLexerCOMMA
		switch {
		case !first:
		case l.calls(open) && after == parser.ArcLexerASSIGN:
			return l.of(open)
		case l.kind(open) == parser.ArcLexerLBRACE && after == parser.ArcLexerCOLON:
			// The table follows the call and its operator.
			if paren, ok := l.pairs[open-2]; ok {
				return l.of(paren)
			}
			return labelLocal
		}
	}
	return labelNone
}

// of returns the label of the call whose paren is at i.
func (l *labels) of(i int) label {
	if l.kind(i-2) == parser.ArcLexerDOT {
		return labelMember
	}
	return labelLocal
}

// calls reports whether the token at i opens the arguments of a call: a paren that
// touches the token before it.
func (l *labels) calls(i int) bool {
	return i > 0 && l.kind(i) == parser.ArcLexerLPAREN &&
		l.code[i-1].GetStop()+1 == l.code[i].GetStart()
}

func (l *labels) kind(i int) int {
	if i < 0 || i >= len(l.code) {
		return antlr.TokenInvalidType
	}
	return l.code[i].GetTokenType()
}

// identifiers calls found with each identifier and each quoted name that the live lexer
// finds in src with cfg, in code and in each placeholder of a format string, in order.
func identifiers(src string, cfg parser.Config, found func(identifier)) {
	words(src, cfg, func(id identifier) {
		if !id.reserved {
			found(id)
		}
	})
}

// words calls found as identifiers does, and with each reserved name too.
func words(src string, cfg parser.Config, found func(identifier)) {
	lexer := parser.NewLexer(src, cfg)
	lexer.RemoveErrorListeners()
	var code []antlr.Token
	for _, t := range lexer.GetAllTokens() {
		if t.GetChannel() == antlr.TokenDefaultChannel {
			code = append(code, t)
		}
	}
	offset := byteOffsets(src)
	dot := func(i int) bool {
		return i >= 0 && i < len(code) && code[i].GetTokenType() == parser.ArcLexerDOT
	}
	asIs := func(expr string) (string, bool) { return expr, true }
	named := labels{code: code, pairs: make(map[int]int)}
	for i, t := range code {
		label := named.next(i)
		at := span{
			start:  offset[t.GetStart()],
			end:    offset[t.GetStop()+1],
			escape: asIs,
		}
		raw := src[at.start:at.end]
		switch t.GetTokenType() {
		case parser.ArcLexerIDENTIFIER:
			found(identifier{
				span:      at,
				name:      raw,
				member:    dot(i-1) || dot(i+1),
				qualified: dot(i - 1),
				callee:    named.calls(i + 1),
				label:     label,
			})
		case parser.ArcLexerSTRUCT:
			if !declaresStruct(code, i) {
				found(identifier{
					span:     at,
					name:     raw,
					member:   dot(i-1) || dot(i+1),
					reserved: true,
				})
			}
		case parser.ArcLexerCHANNEL_PATH:
			name := parser.QuotedName(raw).String()
			found(identifier{span: at, name: name, quoted: true})
		case parser.ArcLexerSTR_LITERAL, parser.ArcLexerSTR_LITERAL_MULTI:
			placeholders(raw, cfg, func(id identifier) {
				id.start, id.end = at.start+id.start, at.start+id.end
				found(id)
			})
		}
	}
}

// placeholders calls words on the source of each placeholder of the format string
// lit, with each span in lit.
func placeholders(lit string, cfg parser.Config, found func(identifier)) {
	body, flags, ok := literal.StripQuotes(lit)
	if !ok || !flags.Format {
		return
	}
	segments, err := literal.FmtStrSplit(body, flags)
	if err != nil {
		return
	}
	// The body follows the r and f prefixes and the opening quote.
	open := strings.IndexAny(lit, "\"'`") + 1
	for _, seg := range segments {
		if !seg.IsPlaceholder {
			continue
		}
		words(seg.Text, cfg, func(id identifier) {
			escape := id.escape
			id.start, id.end = open+seg.Offsets[id.start], open+seg.Offsets[id.end]
			id.escape = func(expr string) (string, bool) {
				inner, ok := escape(expr)
				if !ok {
					return "", false
				}
				return flags.EscapePlaceholder(inner)
			}
			found(id)
		})
	}
}

// byteOffsets returns the byte offset in s of each character of s, and of its end.
func byteOffsets(s string) []int {
	offsets := make([]int, 0, len(s)+1)
	for i := range s {
		offsets = append(offsets, i)
	}
	return append(offsets, len(s))
}

// parsed is a text that parses, with the scope that holds it, ready to analyze.
type parsed struct {
	scope *symbol.Symbol
	// shift is how far the columns of the first line move in scope.
	shift   int
	analyze func()
	// block is the expression of a calculation, whose function the analysis adds under
	// scope.
	block parser.IBlockContext
	// ctx holds the parse tree and what the analysis finds.
	ctx acontext.Context[antlr.ParserRuleContext]
}

// channels returns the channels that the analysis of p read and wrote. Call it after
// analyze.
func (p parsed) channels() (types.Channels, error) {
	if p.block == nil {
		return p.scope.Channels, nil
	}
	fn, err := p.scope.GetChildByParserRule(p.block)
	if err != nil {
		return types.Channels{}, err
	}
	return fn.Channels, nil
}

// Analysis is a text that Rewriter.Analyze bound and analyzed.
type Analysis struct {
	// Scope is the scope that holds the text, for symbol.ScopeAt.
	Scope *symbol.Symbol
	// AST is the parse tree of the text.
	AST antlr.ParserRuleContext
	// Shift is how many characters stand before the first line of the text in AST and
	// in the columns of Scope.
	Shift int
	// Diagnostics is what the analysis reported.
	Diagnostics *diagnostics.Diagnostics
	// Casts is each cast of the text.
	Casts []expression.Cast
	// ctx holds the type of each node and the constraints.
	ctx acontext.Context[antlr.ParserRuleContext]
}

// Analyze binds the text of src as Rewrite does, with the channels that names resolves,
// and analyzes it. It ignores Renames and OldNames. It reports false when the text does
// not parse, or when its graph function does not bind.
func (w Rewriter) Analyze(
	ctx context.Context,
	src Source,
	names symbol.Resolver,
) (Analysis, bool, error) {
	p, ok, err := w.parse(ctx, src, src.Text, names)
	if err != nil || !ok {
		return Analysis{}, false, err
	}
	p.analyze()
	return Analysis{
		Scope:       p.scope,
		AST:         p.ctx.AST,
		Shift:       p.shift,
		Diagnostics: p.ctx.Diagnostics,
		Casts:       expression.Casts(p.ctx),
		ctx:         p.ctx,
	}, true, nil
}

// column returns the column of r in the scope of p.
func (p parsed) column(r Reference) int {
	if r.Line == 1 {
		return r.Column + p.shift
	}
	return r.Column
}

// stored returns w.Config with free lines, as a v0.62 Core parsed each text.
func (w Rewriter) stored() parser.Config {
	cfg := w.Config
	cfg.FreeLines = true
	return cfg
}

// parse parses raw, the text of src or a probe of it, as a v0.62 Core parsed src, and
// binds the scope that holds it under a root that resolves channels with names. It
// reports false when raw does not parse, or when a v0.62 Core could not bind the graph
// function of src.
func (w Rewriter) parse(
	ctx context.Context,
	src Source,
	raw string,
	names symbol.Resolver,
) (parsed, bool, error) {
	root := symbol.NewRoot(names, w.Ambient, symbol.WithModules(w.Modules))
	w.Config = w.stored()
	switch src.Form {
	case FormCalculation:
		if block, diag := parser.ParseBlock("{"+raw+"}", w.Config); diag == nil {
			aCtx := acontext.NewRoot(ctx, block, root).WithConfig(w.Config)
			return parsed{
				scope: root,
				shift: 1,
				analyze: func() {
					typeReturns(aCtx, statement.AnalyzeFunctionBody(aCtx))
				},
				block: block,
				ctx:   aCtx.Child[antlr.ParserRuleContext](aCtx.AST),
			}, true, nil
		}
	case FormBody:
		if block, diag := parser.ParseBlock(raw, w.Config); diag == nil {
			return w.parseBody(ctx, root, block, src)
		}
	case FormProgram, FormModule:
		if t, diag := text.Parse(text.Text{Raw: raw}, w.Config); diag == nil {
			aCtx := acontext.NewRoot(ctx, t.AST, root).
				WithConfig(w.Config).
				WithModule(src.Form == FormModule)
			return parsed{
				scope: root,
				analyze: func() {
					analyzer.AnalyzeProgram(aCtx)
					authority.Analyze(aCtx)
				},
				ctx: aCtx.Child[antlr.ParserRuleContext](aCtx.AST),
			}, true, nil
		}
	default:
		return parsed{}, false, errors.Newf("unknown text form %d", src.Form)
	}
	return parsed{}, false, nil
}

// parseBody binds the graph function of src, whose body is block, under root as a v0.62
// Core bound a graph: with each module imported, and each function of the graph
// declared in order with its inputs and outputs. It reports false when a v0.62 Core
// could not bind the graph either, such as an input named like an earlier function.
func (w Rewriter) parseBody(
	ctx context.Context,
	root *symbol.Symbol,
	block parser.IBlockContext,
	src Source,
) (parsed, bool, error) {
	symbol.AutoImportModules(root)
	// The pass reads one body, so each other function declares an empty one.
	other, diag := parser.ParseBlock("{}", w.Config)
	if diag != nil {
		return parsed{}, false, diag
	}
	fns, index := src.Functions, src.Index
	if len(fns) == 0 {
		fns, index = []GraphFunction{{Key: src.Function}}, 0
	}
	var fn *symbol.Symbol
	for i, f := range fns {
		decl := symbol.Symbol{Name: f.Key, Kind: symbol.KindFunction}
		own := i == index
		switch {
		case own:
			decl.AST = block
			// A literal that the function returns takes the type of its output.
			decl.Type = types.Function(types.FunctionProperties{
				Inputs: src.Inputs, Outputs: src.Outputs,
			})
		case !f.Bodiless:
			decl.AST = other
		}
		added, err := root.Add(ctx, decl)
		if err == nil && own {
			fn = added
			if err = bindParams(ctx, fn, src.Inputs, symbol.KindInput); err == nil {
				err = bindParams(ctx, fn, src.Outputs, symbol.KindOutput)
			}
		}
		if err != nil {
			return parsed{}, false, unlessConflict(err, block)
		}
	}
	aCtx := acontext.NewRoot(ctx, block, root).WithConfig(w.Config).WithScope(fn)
	return parsed{
		scope:   fn,
		analyze: func() { analyzer.AnalyzeBlock(aCtx) },
		ctx:     aCtx.Child[antlr.ParserRuleContext](block),
	}, true, nil
}

// typeReturns gives the type t of a calculation to each literal that it returns, as its
// compile does, and to the statement: `return 10 / 4s` after `return sensor` is 2.5.
func typeReturns(ctx acontext.Context[parser.IBlockContext], t types.Type) {
	for node, typ := range ctx.TypeMap {
		parent, returned := node.GetParent().(parser.IReturnStatementContext)
		if !returned || typ.Kind != types.KindVariable {
			continue
		}
		if err := ctx.Constraints.AddCompatible(typ, t, node, "return"); err != nil {
			ctx.Diagnostics.Add(diagnostics.Error(err, node))
		}
		ctx.TypeMap[parent] = t
	}
}

// unlessConflict returns err, or nil when err is the error of a declaration that reuses
// a name.
func unlessConflict(err error, node antlr.ParserRuleContext) error {
	if diagnostics.Error(err, node).Code == codes.SymbolRedefined.Code {
		return nil
	}
	return err
}

// bindParams adds each of params to scope as a symbol of kind, as the graph analyzer
// does.
func bindParams(
	ctx context.Context,
	scope *symbol.Symbol,
	params types.Params,
	kind symbol.Kind,
) error {
	for _, p := range params {
		if _, err := scope.Add(ctx, symbol.Symbol{
			Name:         p.Name,
			Kind:         kind,
			Type:         p.Type,
			DefaultValue: p.Value,
		}); err != nil {
			return err
		}
	}
	return nil
}

// position returns the line, from 1, and the column in characters, from 0, of the byte
// at offset in text.
func position(text string, offset int) (int, int) {
	line, lineStart := 1, 0
	for i := range offset {
		if text[i] == '\n' {
			line, lineStart = line+1, i+1
		}
	}
	return line, utf8.RuneCountInString(text[lineStart:offset])
}

// TextSites returns each kept reference of res, each with a Dash, and each of its
// Casts as a text site of holder. function names the graph function that holds the
// text, or is empty for none.
func (res Result) TextSites(holder resource.ID, function string) []TextSite {
	var sites []TextSite
	for _, r := range res.References {
		if !r.Kept && r.Dash == "" {
			continue
		}
		sites = append(sites, TextSite{
			Holder:   holder,
			Function: function,
			Name:     r.Name,
			NewName:  r.NewName,
			Line:     r.Line,
			Column:   r.Column,
			Captured: r.Captured,
			// A bound reference that is not captured is kept because another one is.
			BesideCapture: r.Bound && !r.Captured,
			Dash:          r.Dash,
		})
	}
	for _, c := range res.Casts {
		sites = append(sites, TextSite{
			Holder:   holder,
			Function: function,
			Line:     c.Line,
			Column:   c.Column,
			Cast:     &c,
		})
	}
	return sites
}

// StageKept stages the text sites of res (Result.TextSites), so the report of the
// upgrade names each.
func StageKept(
	ctx context.Context,
	tx kv.ReadWriter,
	holder resource.ID,
	function string,
	res Result,
) error {
	for _, site := range res.TextSites(holder, function) {
		if err := stageTextSite(ctx, tx, site); err != nil {
			return err
		}
	}
	return nil
}
