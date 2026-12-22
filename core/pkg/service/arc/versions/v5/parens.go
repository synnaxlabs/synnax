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
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
)

// TouchArc returns a with channelv1.TouchParens run on its text or its function bodies.
func TouchArc(a Arc, cfgs ...parser.Config) Arc {
	touch := func(src string) string { return channelv1.TouchParens(src, cfgs...) }
	b := a.Base()
	src, ok := b.Source.Variant.(GraphSource)
	if !ok {
		return rewriteText(a, touch)
	}
	src.Graph.Functions = slices.Clone(src.Graph.Functions)
	for i, f := range src.Graph.Functions {
		src.Graph.Functions[i].Body.Raw = touch(f.Body.Raw)
	}
	b.Source.Variant = src
	a.SetBase(b)
	return a
}

// NewParenMigration returns the migration that runs TouchArc on every stored Arc.
func NewParenMigration(cfg parser.Config) gorp.Migration {
	return migrate.NewEntry(
		"v63_touch_parens",
		func(_ context.Context, a Arc) (Arc, error) { return TouchArc(a, cfg), nil },
	)
}

// rewriteText returns a with rewrite run on its text, when a holds text.
func rewriteText(a Arc, rewrite func(string) string) Arc {
	b := a.Base()
	src, ok := b.Source.Variant.(TextSource)
	if !ok {
		return a
	}
	if len(src.Text.Doc.Inserts) == 0 {
		src.Text.Raw = rewrite(src.Text.Raw)
	} else {
		raw := src.Text.Materialize().Raw
		rewritten := rewrite(raw)
		if rewritten == raw {
			return a
		}
		src.Text.Doc = text.Create(rewritten)
	}
	b.Source.Variant = src
	a.SetBase(b)
	return a
}
