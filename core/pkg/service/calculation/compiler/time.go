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
	"github.com/synnaxlabs/arc/parser"
	stltime "github.com/synnaxlabs/arc/stl/time"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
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

// timeOfCalls returns the span of each call of time.of in src, parsed with cfg, by the
// span of its argument. An argument that is not one name is a span of no runes.
func timeOfCalls(src string, cfg parser.Config) map[span]span {
	calls := make(map[span]span)
	block, diag := parser.ParseBody(src, cfg)
	if diag != nil {
		return calls
	}
	// The "{" of parser.WrapBlock shifts each position one rune right.
	at := func(tok antlr.Token) int { return tok.GetStart() - 1 }
	end := func(tok antlr.Token) int { return tok.GetStop() }
	var walk func(t antlr.Tree)
	walk = func(t antlr.Tree) {
		for i := range t.GetChildCount() {
			walk(t.GetChild(i))
		}
		postfix, ok := t.(parser.IPostfixExpressionContext)
		if !ok || postfix.GetChildCount() < 2 {
			return
		}
		primary := postfix.PrimaryExpression()
		suffix, ok := postfix.GetChild(1).(parser.IFunctionCallSuffixContext)
		if primary == nil || !ok {
			return
		}
		name := parser.PrimaryName(primary)
		if name.Head != timeModuleName || name.Tail != timeOfName {
			return
		}
		call := span{start: at(primary.GetStart()), end: end(suffix.GetStop())}
		argSpan := span{start: call.end, end: call.end}
		if args := suffix.ArgumentList(); args != nil &&
			len(args.AllExpression()) == 1 &&
			parser.ExpressionName(args.Expression(0)).Head != "" {
			arg := args.Expression(0)
			argSpan = span{start: at(arg.GetStart()), end: end(arg.GetStop())}
		}
		calls[argSpan] = call
	}
	walk(block)
	return calls
}

// timeOfLowering is the expression of a calculation with each call of time.of
// replaced by an input that takes the stamps of its channel.
type timeOfLowering struct {
	// expression is the rewritten expression.
	expression string
	// values holds the inputs that the rewritten expression reads the samples of.
	values []input
	// times holds an input for each channel that a call of time.of names, in the order
	// of its first call.
	times []input
}

// lowerTimeOf rewrites each call of time.of in the expression of cfg, which result
// analyzes, to read an input that a time.of node feeds, since a calculation has no
// host that gives stamps to its body. inputs holds the channels that the expression
// reads. An input that the expression reads only through time.of calls moves to
// times. It returns a validation error when a call cannot be rewritten.
func lowerTimeOf(
	ctx context.Context,
	cfg Config,
	result AnalysisResult,
	inputs []input,
) (timeOfLowering, error) {
	var (
		expr      = cfg.Calculation.Expression
		lowering  = timeOfLowering{expression: expr, values: inputs}
		parserCfg = parser.Config{
			AllowDashedNames: resolver.AllowDashedNames(cfg.ChannelService),
		}
		calls = timeOfCalls(expr, parserCfg)
	)
	if len(calls) == 0 {
		return lowering, nil
	}
	edits, refs, err := editTimeOf(ctx, cfg, parserCfg, result, calls)
	if err != nil {
		return timeOfLowering{}, err
	}
	for i, e := range edits {
		call := calls[span{start: e.Start, end: e.End}]
		edits[i] = text.Edit{Start: call.start, End: call.end, Text: e.Text}
	}
	lowering.expression = text.Rewrite(expr, edits)
	lowering.values = slices.DeleteFunc(slices.Clone(inputs), func(in input) bool {
		key := in.channel.Key()
		return refs.read[key] == refs.timed[key] && refs.timed[key] > 0
	})
	if lowering.times, err = timeInputs(cfg, inputs, refs); err != nil {
		return timeOfLowering{}, err
	}
	return lowering, nil
}

// timeOfRefs counts the channels that an expression names.
type timeOfRefs struct {
	// read counts the references to each channel.
	read map[channel.Key]int
	// timed counts the references to each channel that are the argument of a call.
	timed map[channel.Key]int
	// keyAt holds the channel of the argument of each call, by its first rune.
	keyAt map[int]channel.Key
	// named holds the name of each channel that the expression names.
	named set.Set[string]
	// order holds each channel that a call names, in the order of its first call.
	order []channel.Key
}

// editTimeOf returns an edit that replaces the argument of each of calls, the calls of
// time.of in the expression of cfg, with the input that takes the stamps of its
// channel.
func editTimeOf(
	ctx context.Context,
	cfg Config,
	parserCfg parser.Config,
	result AnalysisResult,
	calls map[span]span,
) ([]text.Edit, timeOfRefs, error) {
	refs := timeOfRefs{
		read:  make(map[channel.Key]int),
		timed: make(map[channel.Key]int),
		keyAt: make(map[int]channel.Key),
		named: make(set.Set[string]),
	}
	edits, refused, err := text.EditPaths(
		ctx,
		cfg.Calculation.Expression,
		parserCfg,
		result.ScopeAt,
		true,
		func(ref text.Reference, ch *symbol.Symbol) (string, bool) {
			if ch == nil {
				return "", false
			}
			key := channel.Key(ch.ID)
			refs.read[key]++
			refs.named.Add(ch.Name)
			if _, ok := calls[span{start: ref.Start, end: ref.End}]; !ok {
				return "", false
			}
			refs.keyAt[ref.Start] = key
			if refs.timed[key] == 0 {
				refs.order = append(refs.order, key)
			}
			refs.timed[key]++
			return timeOfInput(key), true
		},
	)
	if err != nil {
		return nil, timeOfRefs{}, err
	}
	if len(refused) > 0 {
		return nil, timeOfRefs{}, errors.Wrapf(
			validate.ErrValidation,
			"calculation %s declares %s, which time.of(%s) needs",
			cfg.Channel.Name,
			timeOfInput(refs.keyAt[refused[0].Start]),
			refused[0].Name,
		)
	}
	if len(edits) != len(calls) {
		return nil, timeOfRefs{}, errors.Wrapf(
			validate.ErrValidation,
			"time.of in calculation %s takes the name of a channel, such as "+
				"time.of(pressure)",
			cfg.Channel.Name,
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
				cfg.Channel.Name,
				key,
			)
		}
		name := timeOfInput(key)
		if refs.named.Contains(name) {
			return nil, errors.Wrapf(
				validate.ErrValidation,
				"calculation %s reads a channel named %s and calls time.of, which "+
					"needs that name",
				cfg.Channel.Name,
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
