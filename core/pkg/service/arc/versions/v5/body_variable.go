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

	"github.com/synnaxlabs/gorp/migrate"
	v4 "github.com/synnaxlabs/synnax/pkg/service/arc/versions/v4"
)

// BodyVariableArc returns a with v4.DeclareBodyVariables run on its text.
func BodyVariableArc(a Arc) Arc {
	return rewriteText(a, v4.DeclareBodyVariables)
}

// BodyVariableMigration runs BodyVariableArc on every stored Arc.
var BodyVariableMigration = migrate.NewEntry(
	"v63_body_variables",
	func(_ context.Context, a Arc) (Arc, error) {
		return BodyVariableArc(a), nil
	},
)
