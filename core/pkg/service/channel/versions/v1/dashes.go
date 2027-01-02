// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v1

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strings"
	"unicode"

	"github.com/antlr4-go/antlr/v4"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/set"
)

// dashedNames lexes text as a v0.62 Core with channel name validation off did: a '-'
// joins the name around it.
var dashedNames = parser.Config{AllowDashedNames: true}

func isDashed(name string) bool { return strings.Contains(name, "-") }

// StoredConfig returns the config that parses src, which a v0.62 Core stored. A line
// end has no meaning in it. It has dashed names when a name with a '-' stands where
// only a declaration can, after func, sequence, or stage, or before := or $=.
func StoredConfig(src string) parser.Config {
	return parser.Config{AllowDashedNames: declaresDash(src), FreeLines: true}
}

func declaresDash(src string) bool {
	if !isDashed(src) {
		return false
	}
	lexer := parser.NewLexer(src, dashedNames)
	lexer.RemoveErrorListeners()
	tokens := lo.Filter(lexer.GetAllTokens(), func(t antlr.Token, _ int) bool {
		return t.GetChannel() == antlr.TokenDefaultChannel
	})
	for i, t := range tokens {
		if t.GetTokenType() != parser.ArcLexerIDENTIFIER || !isDashed(t.GetText()) {
			continue
		}
		if i > 0 {
			switch tokens[i-1].GetTokenType() {
			case parser.ArcLexerFUNC, parser.ArcLexerSEQUENCE, parser.ArcLexerSTAGE:
				return true
			}
		}
		if i+1 < len(tokens) {
			switch tokens[i+1].GetTokenType() {
			case parser.ArcLexerDECLARE, parser.ArcLexerSTATE_DECLARE:
				return true
			}
		}
	}
	return false
}

// Dash is how the upgrade read a name with a '-' that it warns about.
type Dash string

const (
	// DashName is a name that the upgrade read as one channel, although each of its
	// parts also names something, so the text could mean a subtraction.
	DashName Dash = "name"
	// DashMinus is a name that the upgrade read as a subtraction, although a channel
	// holds it.
	DashMinus Dash = "minus"
	// DashGraph is a function of a graph, or an input or an output of one. The graph
	// holds its name outside the text, so the upgrade left the text as it was.
	DashGraph Dash = "graph"
)

// DashRename returns how text that a v0.62 Core stored reads each channel name, for
// NewDashes. channels holds each channel as it is now, by key, and each staged rename
// of r is put back, as is each TextChannel.OldName. A name reads the channel with the
// highest key that held it.
func DashRename(r kv.Reader, channels map[Key]TextChannel) (*Renames, error) {
	from, err := stagedNames(r, channels)
	if err != nil {
		return nil, err
	}
	t := &Renames{
		bound:    make(map[string]binding, len(channels)),
		channels: make(map[Key]TextChannel, len(channels)),
		given:    make(map[Key]string, len(from)),
	}
	for key, ch := range channels {
		if before := cmp.Or(from[key], ch.OldName); before != "" {
			t.given[key] = ch.Name
			ch.Name = before
		}
		t.channels[key] = ch
		if b, ok := t.bound[ch.Name]; !ok || key > b.key {
			t.bound[ch.Name] = binding{key: key, renamed: isDashed(ch.Name)}
		}
	}
	bindNewNames(t.bound, channels)
	return t, nil
}

// Dashes rewrites text of a v0.62 Core, which could read a '-' as a part of a name, for
// Arc, which reads it as a minus. It puts each dashed channel name in quotes, and
// writes '_' for each '-' of a dashed name that the text declares.
type Dashes struct {
	rewriter Rewriter
	// locals holds the new name of each dashed name that a text declares.
	locals map[string]string
}

var _ TextRewriter = Dashes{}

// NewDashes returns the rewriter of srcs, every text that can import another of them.
// renames is from DashRename, and ambient holds the global symbols beside the channels.
// A dashed name that several texts declare gets one new name, which no name of any text
// or channel holds, before or after the upgrade, so an export and its uses in other
// texts agree.
func NewDashes(
	ctx context.Context,
	renames *Renames,
	ambient []*symbol.Symbol,
	srcs []Source,
) (Dashes, error) {
	d := Dashes{
		rewriter: Rewriter{Renames: renames, Config: dashedNames, Ambient: ambient},
		locals:   make(map[string]string),
	}
	taken, declared := set.New(lo.Values(renames.given)...), make(set.Set[string])
	for _, c := range renames.channels {
		taken.Add(c.Name)
	}
	for _, src := range srcs {
		dashed := false
		identifiers(src.Text, dashedNames, func(id identifier) {
			taken.Add(id.name)
			dashed = dashed || isDashed(id.name)
		})
		taken.Add(src.graphNames()...)
		if !dashed {
			continue
		}
		t, parsed, err := d.read(ctx, src)
		if err != nil {
			return Dashes{}, err
		}
		if parsed {
			declared.Add(t.dashed()...)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(declared)) {
		free := FreeName(strings.ReplaceAll(name, "-", "_"), taken.Contains)
		taken.Add(free)
		d.locals[name] = free
	}
	return d, nil
}

// RewriteAll implements TextRewriter.
func (d Dashes) RewriteAll(ctx context.Context, srcs []Source) ([]Result, error) {
	results := make([]Result, len(srcs))
	for i, src := range srcs {
		var err error
		if results[i], err = d.Rewrite(ctx, src); err != nil {
			return nil, err
		}
	}
	return results, nil
}

// Rewrite rewrites the text of src in the reading that could compile on a v0.62 Core. A
// declaration of a dashed name shows that the Core joined dashes. With none, the text
// is a subtraction when some dashed name names nothing and the parts of each one do.
// The References of the result are each channel name that the rewrite could not put in
// quotes, and the first use of each name with a Dash. The NewName of each is the name
// of its channel after the upgrade.
func (d Dashes) Rewrite(ctx context.Context, src Source) (Result, error) {
	res, err := d.rewrite(ctx, src)
	for i := range res.References {
		ref := &res.References[i]
		if key, ok := d.rewriter.Renames.Bound(ref.Name); ok && ref.Dash != DashGraph {
			ref.NewName = cmp.Or(d.rewriter.Renames.given[key], ref.NewName)
		}
	}
	return res, err
}

// rewrite is Rewrite with the old name of a channel as its NewName.
func (d Dashes) rewrite(ctx context.Context, src Source) (Result, error) {
	res := Result{Text: src.Text, Parsed: true}
	names := bareDashed(src.Text)
	if len(names) == 0 {
		return res, nil
	}
	t, parsed, err := d.read(ctx, src)
	if err != nil {
		return Result{}, err
	}
	if !parsed {
		plain := Rewriter{Renames: d.rewriter.Renames, Ambient: d.rewriter.Ambient}
		_, minus, err := plain.parse(ctx, src, src.Text, resolverOf(plain))
		if err != nil {
			return Result{}, err
		}
		if !minus {
			return d.rewriter.Rewrite(ctx, src)
		}
	}
	if held, ok := lo.Find(names, func(id identifier) bool {
		return !id.member && t.graph.Contains(id.name)
	}); ok {
		res.References = warn(res.References, src.Text, held, DashGraph)
		return res, nil
	}
	proven := parsed && len(t.dashed()) > 0
	if !parsed || !proven && d.isSubtraction(ctx, t, names) {
		for _, id := range names {
			if _, ok := d.rewriter.Renames.Bound(id.name); ok && !id.member {
				res.References = warn(res.References, src.Text, id, DashMinus)
			}
		}
		return res, nil
	}
	return d.write(ctx, src, t, names, proven)
}

// write writes the new name of each of names, the dashed names of t, which is the text
// of src. proven is true when the text shows that the Core joined dashes, so no name
// needs a check.
func (d Dashes) write(
	ctx context.Context,
	src Source,
	t dashText,
	names []identifier,
	proven bool,
) (Result, error) {
	channels, err := d.channels(ctx, src, t)
	if err != nil {
		return Result{}, err
	}
	res := Result{Text: src.Text, Parsed: true}
	var b strings.Builder
	last := 0
	for _, id := range names {
		ref, isChannel := channels[id.start]
		name, ok := d.newName(ctx, t, id, isChannel, proven)
		if !ok {
			continue
		}
		written, ok := id.escape(name)
		if !ok {
			ref.Kept = true
			res.References = append(res.References, ref)
			continue
		}
		if isChannel && !proven && t.parts(ctx, id) {
			res.References = warn(res.References, src.Text, id, DashName)
		}
		b.WriteString(src.Text[last:id.start])
		b.WriteString(written)
		last = id.end
	}
	b.WriteString(src.Text[last:])
	res.Text = b.String()
	return res, nil
}

// warn returns refs with the use id of a name in text and its dash, or refs when they
// hold a use of that name with a dash.
func warn(refs []Reference, text string, id identifier, dash Dash) []Reference {
	if slices.ContainsFunc(refs, func(ref Reference) bool {
		return ref.Name == id.name && ref.Dash != ""
	}) {
		return refs
	}
	line, column := position(text, id.start)
	return append(refs, Reference{
		Name: id.name, NewName: id.name, Line: line, Column: column, Dash: dash,
	})
}

// bareDashed returns each dashed name in text that has no quotes.
func bareDashed(text string) []identifier {
	var names []identifier
	identifiers(text, dashedNames, func(id identifier) {
		if !id.quoted && isDashed(id.name) {
			names = append(names, id)
		}
	})
	return names
}

// newName returns what the rewrite writes for id, a dashed name in t, and false when id
// stays as it is. proven is true when t shows that the Core joined dashes.
func (d Dashes) newName(
	ctx context.Context,
	t dashText,
	id identifier,
	isChannel, proven bool,
) (string, bool) {
	if isChannel {
		return parser.QuotePath(id.name), true
	}
	if name, ok := d.locals[id.name]; ok {
		return name, id.member || t.declared.Contains(id.name) || !t.parts(ctx, id)
	}
	// An imported file does not hold the modules that it imports.
	return strings.ReplaceAll(id.name, "-", "_"),
		id.member && (proven || !t.parts(ctx, id))
}

// isSubtraction reports whether the names of t, which declares no dashed name, read as
// subtractions: at least one of them names nothing, and the parts of each one do.
func (d Dashes) isSubtraction(
	ctx context.Context,
	t dashText,
	names []identifier,
) bool {
	known := lo.EveryBy(names, func(id identifier) bool {
		if _, ok := d.locals[id.name]; ok && (id.member || !t.parts(ctx, id)) {
			return true
		}
		_, ok := d.rewriter.Renames.Bound(id.name)
		return ok && !id.member
	})
	return !known && lo.EveryBy(names, func(id identifier) bool {
		return t.parts(ctx, id)
	})
}

// channels returns each reference of the text of src that reads a dashed channel, by
// its offset. A name that the text declares later and that a v0.62 Core read in part as
// the channel is not one, so its compile fails instead.
func (d Dashes) channels(
	ctx context.Context,
	src Source,
	t dashText,
) (map[int]Reference, error) {
	refs, spans := d.rewriter.find(src.Text, d.rewriter.Renames.Rename)
	reads, err := d.rewriter.readsOf(ctx, src, refs, spans)
	if err != nil {
		return nil, err
	}
	out := make(map[int]Reference, len(refs))
	for i, r := range refs {
		if len(reads[i]) == 0 {
			continue
		}
		if r, err = bind(ctx, t.parsed, r, reads[i]); err != nil {
			return nil, err
		}
		if r.Binding == symbol.KindChannel && !r.Captured {
			out[spans[i].start] = r
		}
	}
	return out, nil
}

// dashText is a text that parses with dashed names, analyzed.
type dashText struct {
	parsed
	// declared holds each name that the text declares, and graph the names of the graph
	// that holds the text (Source.graphNames).
	declared, graph set.Set[string]
}

// read parses and analyzes the text of src with dashed names. It reports false when the
// text does not parse.
func (d Dashes) read(ctx context.Context, src Source) (dashText, bool, error) {
	p, ok, err := d.rewriter.parse(ctx, src, src.Text, resolverOf(d.rewriter))
	if err != nil || !ok {
		return dashText{}, false, err
	}
	p.analyze()
	t := dashText{
		parsed:   p,
		declared: make(set.Set[string]),
		graph:    set.New(src.graphNames()...),
	}
	t.declare(p.scope)
	return t, true, nil
}

// graphNames returns each name that the graph of a FormBody text holds outside the
// text and that the text can use: the key of each function, and each input and output
// of the function of the text.
func (s Source) graphNames() []string {
	names := make([]string, 0, len(s.Functions)+len(s.Inputs)+len(s.Outputs))
	for _, f := range s.Functions {
		names = append(names, f.Key)
	}
	for _, p := range slices.Concat(s.Inputs, s.Outputs) {
		names = append(names, p.Name)
	}
	return names
}

// declare adds the name of each symbol under scope to t.
func (t dashText) declare(scope *symbol.Symbol) {
	for _, child := range scope.Children() {
		t.declared.Add(child.Name)
		t.declare(child)
	}
}

// dashed returns each dashed name that the text declares.
func (t dashText) dashed() []string {
	return lo.Filter(t.declared.Slice(), func(name string, _ int) bool {
		return isDashed(name) && !t.graph.Contains(name)
	})
}

// parts reports whether id reads as a subtraction: each part between its dashes is a
// number, is a number type, or names a symbol, a channel, or a member of a module.
func (t dashText) parts(ctx context.Context, id identifier) bool {
	for i, part := range strings.Split(id.name, "-") {
		if part == "" || i == 0 && id.member || unicode.IsDigit(rune(part[0])) ||
			t.declared.Contains(part) || i > 0 && startsCast(part) {
			continue
		}
		if sym, err := lookup(ctx, t.scope, part); err != nil || sym == nil {
			return false
		}
	}
	return true
}

// startsCast reports whether part is a number type, whose cast can follow a minus. No
// scope holds the types.
func startsCast(part string) bool {
	expr, diag := parser.ParseExpression(part + "(0)")
	if diag != nil {
		return false
	}
	primary := parser.GetPrimaryExpression(expr)
	if primary == nil || primary.TypeCast() == nil {
		return false
	}
	t := primary.TypeCast().Type_().PrimitiveType()
	return t != nil && t.NumericType() != nil
}

func resolverOf(w Rewriter) names { return names{renames: w.Renames} }
