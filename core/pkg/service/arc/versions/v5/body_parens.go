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
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	v4 "github.com/synnaxlabs/synnax/pkg/service/arc/versions/v4"
)

// BodyParensArc returns a with v4.AddBodyParens run on its text.
func BodyParensArc(a Arc, cfgs ...parser.Config) Arc {
	return rewriteText(a, func(src string) string {
		return v4.AddBodyParens(src, cfgs...)
	})
}

// ModuleBodyParensArc returns a with v4.AddImportedBodyParens run on its text.
func ModuleBodyParensArc(a Arc, cfgs ...parser.Config) Arc {
	return rewriteText(a, func(src string) string {
		return v4.AddImportedBodyParens(src, cfgs...)
	})
}

// NewBodyParensMigration returns the migration that adds body parens to stored Arcs.
func NewBodyParensMigration(cfg parser.Config) gorp.Migration {
	return migrate.NewEntry(
		"v63_body_parens",
		func(_ context.Context, a Arc) (Arc, error) {
			// Stored text holds no variable of a body, so the end of a flow is a body.
			return ModuleBodyParensArc(BodyParensArc(a, cfg), cfg), nil
		},
	)
}
