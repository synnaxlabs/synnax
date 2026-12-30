// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package enumeration_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	v1 "github.com/synnaxlabs/synnax/pkg/service/enumeration/versions/v1"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = svctestutil.DescribeNames(func(
	ctx SpecContext,
) svctestutil.Names[enumeration.Key, *enumeration.Enumeration] {
	db := DeferClose(gorp.Wrap(memkv.New()))
	StartRun(db.Run)
	svc := MustOpen(enumeration.OpenService(ctx, enumeration.ServiceConfig{DB: db}))
	return svctestutil.Names[enumeration.Key, *enumeration.Enumeration]{
		DB:   db,
		Kind: "an enumeration",
		New: func(name string) *enumeration.Enumeration {
			return &enumeration.Enumeration{Key: uuid.New(), Name: name}
		},
		Name: func(e *enumeration.Enumeration) string { return e.Name },
		Create: func(
			ctx context.Context,
			tx gorp.Tx,
			e *enumeration.Enumeration,
			rename bool,
		) error {
			return createOne(ctx, svc.NewWriter(tx).WithRenameIfTaken(rename), e)
		},
		Rename: func(
			ctx context.Context,
			tx gorp.Tx,
			e *enumeration.Enumeration,
			name string,
		) error {
			return svc.NewWriter(tx).Apply(ctx, e.Key, enumeration.NewSetAction(
				enumeration.SetPayload{Path: []string{"name"}, Value: name},
			))
		},
		NumberDuplicateNames: svc.NumberDuplicateNames,
		NameMigration:        v1.NameMigration,
		EmptyName:            "Enumeration",
	}
})
