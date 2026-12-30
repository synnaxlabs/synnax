// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package symbol_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/schematic/symbol"
	v5 "github.com/synnaxlabs/synnax/pkg/service/schematic/symbol/versions/v5"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/defaults"
)

var _ = svctestutil.DescribeNames(func(
	_ SpecContext,
) svctestutil.Names[symbol.Key, *symbol.Symbol] {
	return svctestutil.Names[symbol.Key, *symbol.Symbol]{
		DB:   db,
		Kind: "a schematic symbol",
		New: func(name string) *symbol.Symbol {
			return new(defaults.Fill(symbol.Symbol{
				Key: uuid.New(), Name: name, Data: symbol.Spec{Drawing: svg("<svg/>")},
			}))
		},
		Name: func(e *symbol.Symbol) string { return e.Name },
		Create: func(
			ctx context.Context,
			tx gorp.Tx,
			e *symbol.Symbol,
			rename bool,
		) error {
			return svc.NewWriter(tx).WithRenameIfTaken(rename).Create(ctx, e)
		},
		Rename: func(
			ctx context.Context,
			tx gorp.Tx,
			e *symbol.Symbol,
			name string,
		) error {
			_, err := svc.NewWriter(tx).Apply(ctx, e.Key, symbol.NewSetAction(
				symbol.SetPayload{Path: []string{"name"}, Value: name},
			))
			return err
		},
		NumberDuplicateNames: svc.NumberDuplicateNames,
		NameMigration:        v5.NameMigration,
		EmptyName:            "Symbol",
	}
})
