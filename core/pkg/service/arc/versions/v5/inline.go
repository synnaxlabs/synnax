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

	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	v4 "github.com/synnaxlabs/synnax/pkg/service/arc/versions/v4"
)

// InlineArc returns a with inline on each anonymous stage or sequence of its text.
func InlineArc(a Arc, cfgs ...parser.Config) Arc {
	b := a.Base()
	src, ok := b.Source.Variant.(TextSource)
	if !ok {
		return a
	}
	if len(src.Text.Doc.Inserts) == 0 {
		src.Text.Raw = v4.AddInline(src.Text.Raw, cfgs...)
	} else {
		raw := src.Text.Materialize().Raw
		rewritten := v4.AddInline(raw, cfgs...)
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
	return migrate.NewEntry(
		"v63_inline_bodies",
		func(_ context.Context, a Arc) (Arc, error) { return InlineArc(a, cfg), nil },
	)
}
