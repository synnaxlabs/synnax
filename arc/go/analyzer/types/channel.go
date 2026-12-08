// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package types

import (
	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
)

// CheckChannel reports whether code can read or write sym. When sym is a channel whose
// data type Arc has no type for, such as bytes, it adds an error at ctx that names sym
// and reports false.
func CheckChannel[T antlr.ParserRuleContext](
	ctx context.Context[T],
	sym *symbol.Symbol,
) bool {
	if sym.Type.Kind != types.KindChan || sym.Type.Unwrap().Kind != types.KindInvalid {
		return true
	}
	ctx.Diagnostics.Add(codes.UnsupportedChannel.Atf(ctx.AST,
		"Arc has no type for the data type of channel '%s'", sym.Name))
	return false
}
