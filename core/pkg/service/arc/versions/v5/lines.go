// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v5

import (
	"context"
	"slices"

	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/gorp/migrate"
	v4 "github.com/synnaxlabs/synnax/pkg/service/arc/versions/v4"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
)

// LineArc returns a, which a v0.62 Core wrote, with the lines of its text or of its
// function bodies as parser.FixLines puts them. A text that does not parse stays as it
// is.
func LineArc(a Arc) Arc {
	b := a.Base()
	src, ok := b.Source.Variant.(GraphSource)
	if !ok {
		return rewriteText(a, func(src string) string {
			_, cfg, diag := v4.ParseStored(src)
			if diag != nil {
				return src
			}
			fixed, _ := parser.FixLines(src, cfg)
			return fixed
		})
	}
	src.Graph.Functions = slices.Clone(src.Graph.Functions)
	for i, f := range src.Graph.Functions {
		src.Graph.Functions[i].Body.Raw = fixBlockLines(f.Body.Raw)
	}
	b.Source.Variant = src
	a.SetBase(b)
	return a
}

// fixBlockLines rewrites src, the body of a graph function in its braces.
func fixBlockLines(src string) string {
	fixed, _ := parser.FixBlockLines(src, channelv1.StoredConfig(src))
	return fixed
}

// LineMigration runs LineArc on every stored Arc. It runs after the other rewrites of
// v0.62 text, which read a line end as a space.
var LineMigration = migrate.NewEntry(
	"v63_lines",
	func(_ context.Context, a Arc) (Arc, error) { return LineArc(a), nil },
)
