// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package schematic_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	v14 "github.com/synnaxlabs/synnax/pkg/service/schematic/versions/v14"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
)

var _ = svctestutil.DescribeNames(func(
	_ SpecContext,
) svctestutil.Names[schematic.Key, *schematic.Schematic] {
	return svctestutil.Names[schematic.Key, *schematic.Schematic]{
		DB:   db,
		Kind: "a schematic",
		New: func(name string) *schematic.Schematic {
			return &schematic.Schematic{Key: uuid.New(), Name: name, Project: &proj.Key}
		},
		Name: func(e *schematic.Schematic) string { return e.Name },
		Create: func(
			ctx context.Context,
			tx gorp.Tx,
			e *schematic.Schematic,
			rename bool,
		) error {
			return svc.NewWriter(tx).WithRenameIfTaken(rename).Create(ctx, e)
		},
		Rename: func(
			ctx context.Context,
			tx gorp.Tx,
			e *schematic.Schematic,
			name string,
		) error {
			_, err := svc.NewWriter(tx).Apply(ctx, e.Key, schematic.NewSetAction(
				schematic.SetPayload{Path: []string{"name"}, Value: name},
			))
			return err
		},
		NumberDuplicateNames: svc.NumberDuplicateNames,
		NameMigration:        v14.NameMigration,
		EmptyName:            "Schematic",
	}
})
