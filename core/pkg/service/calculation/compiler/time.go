// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package compiler

import (
	"context"
	"fmt"
	"slices"

	"github.com/antlr4-go/antlr/v4"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/parser"
	stltime "github.com/synnaxlabs/arc/stl/time"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

const (
	// timeModuleName is the name of the module of time.of.
	timeModuleName = "time"
	// timeOfName is the name of time.of in its module.
	timeOfName = "of"
	// timeOfNode is the type of the node that gives the stamps of a channel.
	timeOfNode = timeModuleName + "." + timeOfName
)

// timeModule returns the time module that a calculation can call, which holds only
// time.of. It is an alias in the ambient scope, not in the root, so a channel named
// time still wins a read of that name: the root asks its channels before its parent.
func timeModule() *symbol.Symbol {
	mod := &symbol.Symbol{Name: timeModuleName, Kind: symbol.KindModule}
	mod.AddChild(stltime.OfSymbol())
	return &symbol.Symbol{
		Name:   timeModuleName,
		Kind:   symbol.KindModuleAlias,
		Target: mod,
	}
}

// timeOfInput returns the name of the input that takes the stamps of the channel with
// key.
func timeOfInput(key channel.Key) string { return fmt.Sprintf("time_of_%d", key) }

// span is a range of runes of a text.
type span struct{ start, end int }

// CallsTimeOf reports whether expression calls time.of, also in a placeholder of a
// format string. A comment or the text of a string that holds such a call does not
// count.
func CallsTimeOf(expression string) bool { return len(timeOfCalls(expression)) > 0 }

// timeOfCalls returns the span of each call of time.of in src by the span of its
// argument. It finds the calls in the placeholders of format strings too.
func timeOfCalls(src string) map[span]span {
	lexer := parser.NewLexer(src, parser.Config{})
	lexer.RemoveErrorListeners()
	code := lexer.GetAllTokens()
	placeholders := text.Placeholders(code, parser.Config{})
	parts := make([][]antlr.Token, 0, len(placeholders)+1)
	parts = append(parts, code)
	for _, p := range placeholders {
		parts = append(parts, p.Tokens)
	}
	calls := make(map[span]span)
	for _, tokens := range parts {
		tokens = lo.Filter(tokens, func(t antlr.Token, _ int) bool {
			return t.GetChannel() == antlr.TokenDefaultChannel
		})
		for i := 3; i < len(tokens); i++ {
			if tokens[i].GetTokenType() != parser.ArcLexerLPAREN ||
				tokens[i-1].GetText() != timeOfName ||
				tokens[i-2].GetTokenType() != parser.ArcLexerDOT ||
				tokens[i-3].GetText() != timeModuleName {
				continue
			}
			closing := closingParen(tokens, i)
			if closing < 0 {
				continue
			}
			arg := span{
				start: tokens[i+1].GetStart(),
				end:   tokens[closing-1].GetStop() + 1,
			}
			calls[arg] = span{
				start: tokens[i-3].GetStart(),
				end:   tokens[closing].GetStop() + 1,
			}
		}
	}
	return calls
}

// closingParen returns the index in tokens of the parenthesis that closes the one at
// index open, or -1 for none.
func closingParen(tokens []antlr.Token, open int) int {
	depth := 0
	for i := open; i < len(tokens); i++ {
		switch tokens[i].GetTokenType() {
		case parser.ArcLexerLPAREN:
			depth++
		case parser.ArcLexerRPAREN:
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// timeOfLowering is the expression of a calculation with each call of time.of
// replaced by an input that takes the stamps of its channel.
type timeOfLowering struct {
	// expression is the rewritten expression.
	expression string
	// inputs holds what the rewritten expression reads: an input for each channel, in
	// the order that the expression first names them, then the stamps of each channel
	// whose samples it reads too.
	inputs []input
}

// lowerTimeOf rewrites each call of time.of in the expression of cfg, which result
// analyzes, to read an input that a time.of node feeds, since a calculation has no
// host that gives stamps to its body. inputs holds the channels that the expression
// reads. An input that the expression reads only through time.of calls takes the stamps
// of its channel. It returns a validation error when a call cannot be rewritten.
func lowerTimeOf(
	ctx context.Context,
	cfg Config,
	result AnalysisResult,
	inputs []input,
) (timeOfLowering, error) {
	var (
		expr     = cfg.Calculation.Expression
		lowering = timeOfLowering{expression: expr, inputs: inputs}
		calls    = timeOfCalls(expr)
	)
	if len(calls) == 0 {
		return lowering, nil
	}
	edits, refs, err := editTimeOf(ctx, cfg, result, calls)
	if err != nil {
		return timeOfLowering{}, err
	}
	lowering.expression = text.Rewrite(expr, edits)
	times, err := timeInputs(cfg, inputs, refs)
	if err != nil {
		return timeOfLowering{}, err
	}
	lowering.inputs = slices.Clone(inputs)
	for _, in := range times {
		key := in.channel.Key()
		if refs.read[key] > refs.timed[key] {
			lowering.inputs = append(lowering.inputs, in)
			continue
		}
		i := slices.IndexFunc(inputs, func(in input) bool {
			return in.channel.Key() == key
		})
		lowering.inputs[i] = in
	}
	return lowering, nil
}

// timeOfRefs counts the channels that an expression names.
type timeOfRefs struct {
	// read counts the references to each channel.
	read map[channel.Key]int
	// timed counts the references to each channel that are the argument of a call.
	timed map[channel.Key]int
	// named holds the name of each channel that the expression names.
	named set.Set[string]
	// order holds each channel that a call names, in the order of its first call.
	order []channel.Key
}

// editTimeOf returns an edit that replaces each of calls, the calls of time.of in the
// expression of cfg, with the input that takes the stamps of its channel. It returns a
// validation error when a symbol that is not a channel takes the name of the input.
func editTimeOf(
	ctx context.Context,
	cfg Config,
	result AnalysisResult,
	calls map[span]span,
) ([]text.Edit, timeOfRefs, error) {
	refs := timeOfRefs{
		read:  make(map[channel.Key]int),
		timed: make(map[channel.Key]int),
		named: make(set.Set[string]),
	}
	edits := make([]text.Edit, 0, len(calls))
	for _, ref := range text.References(cfg.Calculation.Expression, parser.Config{}) {
		scope := result.ScopeAt(ref.Line, ref.Column)
		ch, _, err := text.Bind(ctx, scope, ref.Name)
		if err != nil {
			return nil, timeOfRefs{}, err
		}
		if ch == nil {
			continue
		}
		key := channel.Key(ch.ID)
		refs.read[key]++
		refs.named.Add(ch.Name)
		call, ok := calls[span{start: ref.Start, end: ref.End}]
		if !ok {
			continue
		}
		name := timeOfInput(key)
		if scope.Captures(name) {
			return nil, timeOfRefs{}, errors.Wrapf(
				validate.ErrValidation,
				"calculation %s declares %s, which time.of(%s) needs",
				cfg.Channel.Handle,
				name,
				ref.Name,
			)
		}
		if refs.timed[key] == 0 {
			refs.order = append(refs.order, key)
		}
		refs.timed[key]++
		edits = append(edits, text.Edit{Start: call.start, End: call.end, Text: name})
	}
	if len(edits) != len(calls) {
		return nil, timeOfRefs{}, errors.Wrapf(
			validate.ErrValidation,
			"time.of in calculation %s takes the name of a channel, such as "+
				"time.of(pressure)",
			cfg.Channel.Handle,
		)
	}
	return edits, refs, nil
}

// timeInputs returns an input that takes the stamps of each channel that refs.order
// holds, from inputs. It returns a validation error when a channel that the expression
// of cfg names takes the name of one of the inputs.
func timeInputs(cfg Config, inputs []input, refs timeOfRefs) ([]input, error) {
	times := make([]input, 0, len(refs.order))
	for _, key := range refs.order {
		i := slices.IndexFunc(inputs, func(in input) bool {
			return in.channel.Key() == key
		})
		if i < 0 {
			return nil, errors.Newf(
				"calculation %s calls time.of on channel %d, which it does not read",
				cfg.Channel.Handle,
				key,
			)
		}
		name := timeOfInput(key)
		if refs.named.Contains(name) {
			return nil, errors.Wrapf(
				validate.ErrValidation,
				"calculation %s reads a channel named %s and calls time.of, which "+
					"needs that name",
				cfg.Channel.Handle,
				name,
			)
		}
		times = append(times, input{
			channel: inputs[i].channel,
			param:   types.Param{Name: name, Type: types.TimeStamp()},
			times:   true,
		})
	}
	return times, nil
}
