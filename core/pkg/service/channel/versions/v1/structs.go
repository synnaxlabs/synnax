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
	"maps"
	"strconv"
	"strings"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

const (
	// StructWord is the word that a v0.62 Core read as a name and that Arc reserves.
	StructWord = "struct"
	// HeldStruct stands for the name struct in stored text, from HoldStructs until
	// Structs writes its new name.
	HeldStruct = "sy_v63_held_struct"
)

// structNameKey holds the new name that the upgrade gave each name struct in the Arcs
// of the Core (SetStructName).
var structNameKey = []byte("sy_v63_struct_name")

// SetStructName records name as the new name of each name struct in the Arcs of the
// Core, so that an Arc file that uses a module of the Core gets it too.
func SetStructName(ctx context.Context, w kv.Writer, name string) error {
	return w.Set(ctx, structNameKey, []byte(name))
}

// StructName returns the name that SetStructName recorded, or struct_1 for none.
func StructName(r kv.Reader) (string, error) {
	return storedName(r, structNameKey, firstName(StructWord))
}

// storedName returns the name that r holds at key, or first for none.
func storedName(r kv.Reader, key []byte, first string) (string, error) {
	value, closer, err := r.Get(key)
	if errors.Is(err, query.ErrNotFound) {
		return first, nil
	}
	if err != nil {
		return "", err
	}
	name := string(value)
	if err = closer.Close(); err != nil {
		return "", err
	}
	return name, nil
}

// HoldStructs writes HeldStruct for each name struct in src, text of a v0.62 Core, so
// that the passes before Structs can parse src. They know no channel, so they cannot
// tell whether the name reads one. It is idempotent.
func HoldStructs(src string) string {
	if !strings.Contains(src, StructWord) {
		return src
	}
	var held []span
	words(src, StoredConfig(src), func(id identifier) {
		if id.reserved {
			held = append(held, id.span)
		}
	})
	return replaceSpans(src, held, HeldStruct)
}

// replaceSpans returns src with to in place of each of spans, which are in order.
func replaceSpans(src string, spans []span, to string) string {
	var b strings.Builder
	last := 0
	for _, sp := range spans {
		b.WriteString(src[last:sp.start])
		b.WriteString(to)
		last = sp.end
	}
	b.WriteString(src[last:])
	return b.String()
}

// declaresStruct reports whether the word struct at i in tokens starts a declaration,
// which no v0.62 text holds: first on its line or after export, with a name and a brace
// after it.
func declaresStruct(tokens []antlr.Token, i int) bool {
	if i+2 >= len(tokens) || tokens[i+1].GetLine() != tokens[i].GetLine() {
		return false
	}
	first := i == 0 || tokens[i-1].GetLine() != tokens[i].GetLine() ||
		tokens[i-1].GetTokenType() == parser.ArcLexerEXPORT
	return first && tokens[i+1].GetTokenType() == parser.ArcLexerIDENTIFIER &&
		tokens[i+2].GetTokenType() == parser.ArcLexerLBRACE
}

// HoldStructMigration runs HoldStructs on each calculation.
var HoldStructMigration = migrate.NewEntry(
	"v63_hold_calculation_structs",
	func(_ context.Context, c Channel) (Channel, error) {
		c.Expression = HoldStructs(c.Expression)
		return c, nil
	},
)

// Structs rewrites text that HoldStructs changed. It puts the name in quotes where it
// reads the channel struct, and writes one new name everywhere else. It runs before
// Dashes and every other pass that knows the channels.
type Structs struct {
	rewriter Rewriter
	// name is the new name, and shared the one of a module member and in an import
	// path.
	// They differ only in a file that holds another shared.
	name, shared string
}

var _ TextRewriter = Structs{}

// NewStructs returns the rewriter of srcs, every text that can import another of them.
// renames is from DashRename, and ambient holds the global symbols beside the channels.
// The new name is struct_1, or the next of struct_2 and so on that no text, channel, or
// name in taken holds. All of srcs share it, so an export and its uses in other texts
// agree.
func NewStructs(
	renames *Renames,
	ambient []*symbol.Symbol,
	srcs []Source,
	taken ...string,
) Structs {
	used := namesIn(renames, srcs)
	used.Add(taken...)
	name := freeName(StructWord, used)
	return Structs{
		rewriter: Rewriter{Renames: heldRenames(renames), Ambient: ambient},
		name:     name,
		shared:   name,
	}
}

// NewFileStructs returns the rewriter of srcs, the texts of one Arc file. shared is the
// new name in the Arcs of the Core (StructName). The file uses it too, so that it
// agrees with a module of the Core and with the other files, except for its own names
// when a text or a channel holds shared.
func NewFileStructs(
	renames *Renames,
	ambient []*symbol.Symbol,
	srcs []Source,
	shared string,
) Structs {
	s := Structs{
		rewriter: Rewriter{Renames: heldRenames(renames), Ambient: ambient},
		name:     shared,
		shared:   shared,
	}
	if used := namesIn(renames, srcs); used.Contains(shared) {
		s.name = freeName(StructWord, used)
	}
	return s
}

// namesIn returns each name that one of srcs or a channel holds, before or after the
// upgrade.
func namesIn(renames *Renames, srcs []Source) set.Set[string] {
	used := make(set.Set[string])
	used.Add(renames.given...)
	for _, c := range renames.channels {
		used.Add(c.Name)
	}
	for _, src := range srcs {
		used.Add(src.graphNames()...)
		identifiers(src.Text, StoredConfig(src.Text), func(id identifier) {
			used.Add(id.name)
		})
	}
	return used
}

// firstName is the first new name that an upgrade tries for name.
func firstName(name string) string { return name + "_1" }

// freeName returns the first of name_1, name_2, and so on that used does not hold.
func freeName(name string, used set.Set[string]) string {
	free := firstName(name)
	for i := 2; used.Contains(free); i++ {
		free = name + "_" + strconv.Itoa(i)
	}
	return free
}

// heldRenames returns renames with HeldStruct bound to the channel that struct reads.
// With no such channel it is bound to one that does not exist, so that a rewrite puts
// the name of a deleted channel in quotes too.
func heldRenames(renames *Renames) *Renames {
	held := *renames
	held.bound, held.channels = maps.Clone(renames.bound), maps.Clone(renames.channels)
	b, ok := held.bound[StructWord]
	if !ok {
		held.channels[b.key] = TextChannel{Name: StructWord, DataType: telem.Float64T}
	}
	held.bound[HeldStruct] = binding{key: b.key, renamed: true}
	return &held
}

// Name returns the new name of each name struct that reads no channel and is no member
// of a module.
func (s Structs) Name() string { return s.name }

// ModuleName returns the new name of a module or a folder named struct.
func (s Structs) ModuleName() string { return s.shared }

// RewriteAll implements TextRewriter.
func (s Structs) RewriteAll(ctx context.Context, srcs []Source) ([]Result, error) {
	results := make([]Result, len(srcs))
	for i, src := range srcs {
		var err error
		if results[i], err = s.rewrite(ctx, src); err != nil {
			return nil, err
		}
	}
	return results, nil
}

// rewrite rewrites the text of src. A text that does not parse gets the word struct
// back. A name that the text declares only below its use gets the new name there too,
// since a v0.62 Core analyzed such a use as the channel, but its program read the
// symbol. The References of the result are these uses, at their place in the new text.
func (s Structs) rewrite(ctx context.Context, src Source) (Result, error) {
	if !strings.Contains(src.Text, HeldStruct) {
		return Result{Text: src.Text, Parsed: true}, nil
	}
	w := s.rewriter
	src.Text, w.Config = s.joinDashes(src.Text)
	base, parsed, err := w.parse(ctx, src, src.Text, resolverOf(w))
	if err != nil {
		return Result{}, err
	}
	if !parsed {
		return Result{Text: strings.ReplaceAll(src.Text, HeldStruct, StructWord)}, nil
	}
	channels, captured, err := channelReads(ctx, w, src, base)
	if err != nil {
		return Result{}, err
	}
	paths := s.importPaths(src.Text, base.ctx.AST)
	res := Result{Parsed: true}
	var b strings.Builder
	last := 0
	identifiers(src.Text, w.Config, func(id identifier) {
		if id.name != HeldStruct {
			return
		}
		name := s.name
		if path, ok := paths[id.start]; ok {
			name = path
		} else if id.qualified {
			name = s.shared
		} else if channels.Contains(id.start) {
			// Each string that has placeholders can hold a single quote.
			name, _ = id.escape(parser.QuotePath(StructWord))
		}
		b.WriteString(src.Text[last:id.start])
		if captured.Contains(id.start) {
			line, column := position(b.String(), b.Len())
			res.References = append(res.References, Reference{
				Name:     StructWord,
				NewName:  StructWord,
				Line:     line,
				Column:   column,
				Binding:  symbol.KindChannel,
				Bound:    true,
				Captured: true,
				Kept:     true,
			})
		}
		b.WriteString(name)
		last = id.end
	})
	b.WriteString(src.Text[last:])
	res.Text = b.String()
	return res, nil
}

// channelReads returns the offset of each HeldStruct in the text of src that reads the
// channel, and of each that a later symbol of the text takes. base is src, parsed.
func channelReads(
	ctx context.Context,
	w Rewriter,
	src Source,
	base parsed,
) (channels, captured set.Set[int], err error) {
	base.analyze()
	refs, spans := w.find(src.Text, func(name string) (string, bool) {
		return StructWord, name == HeldStruct
	})
	reads, err := w.readsOf(ctx, src, refs, spans)
	if err != nil {
		return nil, nil, err
	}
	channels, captured = make(set.Set[int]), make(set.Set[int])
	for i, r := range refs {
		if len(reads[i]) == 0 {
			continue
		}
		if r, err = bind(ctx, base, r, reads[i]); err != nil {
			return nil, nil, err
		}
		switch {
		case r.Captured:
			captured.Add(spans[i].start)
		case r.Binding == symbol.KindChannel:
			channels.Add(spans[i].start)
		}
	}
	return channels, captured, nil
}

// importPaths returns the new text of each HeldStruct in an import path of text, by its
// offset. ast is text, parsed. A module that an import binds to HeldStruct gets the
// alias s.name where that differs, so that the uses of the module keep one name.
func (s Structs) importPaths(text string, ast antlr.ParserRuleContext) map[int]string {
	program, ok := ast.(parser.IProgramContext)
	if !ok {
		return nil
	}
	paths := make(map[int]string)
	offset := byteOffsets(text)
	for _, imported := range parser.Imports(program) {
		path := imported.AST.ImportPath()
		segments := path.AllIDENTIFIER()
		if head := path.ImportPathHead().IDENTIFIER(); head != nil {
			segments = append([]antlr.TerminalNode{head}, segments...)
		}
		for i, segment := range segments {
			if segment.GetText() != HeldStruct {
				continue
			}
			name := s.shared
			if i == len(segments)-1 && imported.AST.AS() == nil && s.name != s.shared {
				name += " as " + s.name
			}
			paths[offset[segment.GetSymbol().GetStart()]] = name
		}
	}
	return paths
}

// joinDashes returns the config that lexes text as a v0.62 Core read it, with struct
// back in each name with a '-', such as struct-1, for Dashes. The Core joined dashes
// when the text declares a name with a '-', or when a channel holds one with struct.
func (s Structs) joinDashes(text string) (string, parser.Config) {
	var joined []identifier
	cfg := StoredConfig(text)
	for _, id := range bareDashed(text) {
		name := strings.ReplaceAll(id.name, HeldStruct, StructWord)
		if name == id.name {
			continue
		}
		if _, ok := s.rewriter.Renames.Bound(name); ok {
			cfg = dashedNames
		}
		id.name = name
		joined = append(joined, id)
	}
	if !cfg.AllowDashedNames {
		return text, cfg
	}
	var b strings.Builder
	last := 0
	for _, id := range joined {
		b.WriteString(text[last:id.start])
		b.WriteString(id.name)
		last = id.end
	}
	b.WriteString(text[last:])
	return b.String(), cfg
}
