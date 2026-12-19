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

// BodyVariableArc returns a with v4.DeclareBodyVariables run on its text.
func BodyVariableArc(a Arc, cfgs ...parser.Config) Arc {
	return rewriteText(a, func(src string) string {
		return v4.DeclareBodyVariables(src, cfgs...)
	})
}

// NewBodyVariableMigration returns the migration that runs BodyVariableArc on each Arc.
func NewBodyVariableMigration(cfg parser.Config) gorp.Migration {
	return migrate.NewEntry(
		"v63_body_variables",
		func(_ context.Context, a Arc) (Arc, error) {
			return BodyVariableArc(a, cfg), nil
		},
	)
}
