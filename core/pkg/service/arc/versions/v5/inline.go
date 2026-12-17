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

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	v4 "github.com/synnaxlabs/synnax/pkg/service/arc/versions/v4"
	"go.uber.org/zap"
)

// InlineArc returns a with inline on each anonymous stage or sequence of its text.
func InlineArc(a Arc, cfgs ...parser.Config) Arc {
	return rewriteText(a, func(src string) string { return v4.AddInline(src, cfgs...) })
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

// NewInlineMigration returns the migration that runs InlineArc on every stored Arc.
func NewInlineMigration(cfg parser.Config) gorp.Migration {
	return migrate.NewInstrumentedEntry(
		"v63_inline_bodies",
		func(_ context.Context, old Arc, ins alamos.Instrumentation) (Arc, error) {
			before := rawText(old)
			a := InlineArc(old, cfg)
			after := rawText(a)
			if after == before {
				return a, nil
			}
			if _, diag := parser.Parse(after, cfg); diag != nil {
				ins.L.Warn(
					"added inline to an Arc that does not parse",
					zap.Stringer("arc", a.Base().Key),
					zap.Error(diag),
				)
			}
			return a, nil
		},
	)
}

// rawText returns the text of a, or nothing when a holds no text.
func rawText(a Arc) string {
	src, ok := a.Base().Source.Variant.(TextSource)
	if !ok {
		return ""
	}
	return src.Text.Materialize().Raw
}
