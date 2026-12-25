// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package authority provides semantic analysis for Arc authority declarations.
package authority

import (
	"fmt"
	"strconv"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/analyzer/codes"
	acontext "github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/formatter"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
)

const removeTitle = "Remove authority"

// Analyze validates authority blocks in a program and returns the Authorities.
// It checks:
//  1. Authority values are in range 0-255
//  2. At most one bare numeric default
//  3. Each entry names a channel or an alias of one
//  4. No duplicate channel entries
//  5. Authority blocks appear before function/flow/sequence declarations
func Analyze(
	ctx acontext.Context[parser.IProgramContext],
) ir.Authorities {
	var (
		config          ir.Authorities
		seenDeclaration bool
		hasDefault      bool
		// names holds the name of the entry that gave each channel its authority.
		names = make(map[uint32]string)
	)
	for _, item := range ctx.AST.AllTopLevelItem() {
		authBlock := item.AuthorityBlock()
		if authBlock == nil {
			// Imports may freely precede the authority block.
			if item.ImportStatement() != nil {
				continue
			}
			seenDeclaration = true
			continue
		}
		if seenDeclaration {
			ctx.Diagnostics.Add(codes.AuthorityPlacement.Atf(
				authBlock,
				"authority declaration must appear before function, flow, and sequence declarations",
			))
			continue
		}

		// Simple form: authority 200
		if lit := authBlock.INTEGER_LITERAL(); lit != nil {
			if hasDefault {
				ctx.Diagnostics.Add(codes.AuthorityDefault.Atf(
					authBlock,
					"multiple default authority values",
				).WithEdits(removeTitle, formatter.RemoveStatement(authBlock)))
				continue
			}
			v, ok := parseAuthorityValue(ctx.Diagnostics, authBlock, lit.GetText())
			if ok {
				hasDefault = true
				config.Default = &v
			}
			continue
		}

		// Grouped form: authority ( ... )
		for _, entry := range authBlock.AllAuthorityEntry() {
			analyzeEntry(ctx, entry, &config, &hasDefault, names)
		}
	}
	return config
}

func analyzeEntry(
	ctx acontext.Context[parser.IProgramContext],
	entry parser.IAuthorityEntryContext,
	config *ir.Authorities,
	hasDefault *bool,
	names map[uint32]string,
) {
	if n := parser.AuthorityEntryName(entry); n.Head != "" {
		analyzeChannelEntry(ctx, entry, n, config, names)
		return
	}
	if *hasDefault {
		ctx.Diagnostics.Add(codes.AuthorityDefault.Atf(
			entry,
			"multiple default authority values",
		).WithEdits(removeTitle, formatter.RemoveStatement(entry)))
		return
	}
	v, ok := parseAuthorityValue(
		ctx.Diagnostics,
		entry,
		entry.INTEGER_LITERAL().GetText(),
	)
	if !ok {
		return
	}
	*hasDefault = true
	config.Default = &v
}

func analyzeChannelEntry(
	ctx acontext.Context[parser.IProgramContext],
	entry parser.IAuthorityEntryContext,
	n parser.Name,
	config *ir.Authorities,
	names map[uint32]string,
) {
	name := n.String()
	sym, err := ctx.ResolveName(n)
	_, undefined := errors.AsType[*symbol.UndefinedSymbolError](err)
	switch {
	// A clash and a path that names nothing each report their own error.
	case err != nil && (!undefined || !n.Bare()):
		ctx.Diagnostics.Add(diagnostics.Error(err, entry))
		return
	case err != nil:
		ctx.Diagnostics.Add(codes.SymbolUndefined.Atf(
			entry,
			"channel '%s' not found",
			name,
		))
		return
	// The declaration of the variable already reports why it has no type.
	case sym.IsValueVariable() && !sym.Type.IsValid():
		return
	}
	// A bare name, a path, and an alias can name one channel, so entries compare by
	// key.
	key, ok, err := channelKey(ctx, sym)
	if err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, entry))
		return
	}
	if !ok {
		d := codes.ChannelExpected.Atf(entry, "%s is not a channel", name)
		if n.Bare() {
			d = d.WithNote(parser.QuoteHint(name))
		}
		ctx.Diagnostics.Add(d)
		return
	}
	if first, ok := names[key]; ok {
		message := fmt.Sprintf("duplicate authority: '%s'", name)
		if name != first {
			message += fmt.Sprintf(" is the same channel as '%s'", first)
		}
		ctx.Diagnostics.Add(codes.AuthorityDuplicate.Atf(entry, "%s", message).
			WithEdits(removeTitle, formatter.RemoveStatement(entry)))
		return
	}
	v, ok := parseAuthorityValue(
		ctx.Diagnostics,
		entry,
		entry.INTEGER_LITERAL().GetText(),
	)
	if !ok {
		return
	}
	if config.Channels == nil {
		config.Channels = make(map[uint32]uint8)
	}
	config.Channels[key] = v
	names[key] = name
}

// channelKey returns the key of the channel that sym is or is an alias of. It reports
// false when there is no such channel.
func channelKey(
	ctx acontext.Context[parser.IProgramContext],
	sym *symbol.Symbol,
) (uint32, bool, error) {
	if sym.Kind == symbol.KindChannel {
		return uint32(sym.ID), true, nil
	}
	if sym.SourceID == nil {
		return 0, false, nil
	}
	// The source can also be a variable that holds a calculation.
	key := uint32(*sym.SourceID)
	_, err := ctx.Scope.ResolveChannelKey(ctx, key)
	if _, undefined := errors.AsType[*symbol.UndefinedSymbolError](err); undefined {
		return 0, false, nil
	}
	return key, err == nil, err
}

func parseAuthorityValue(
	diag *diagnostics.Diagnostics,
	node antlr.ParserRuleContext,
	text string,
) (uint8, bool) {
	v, err := strconv.ParseUint(text, 10, 64)
	if err != nil || v > 255 {
		diag.Add(codes.AuthorityValue.Atf(
			node,
			"authority value must be an integer in range 0-255, got '%s'",
			text,
		))
		return 0, false
	}
	return uint8(v), true
}
