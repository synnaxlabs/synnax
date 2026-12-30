// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package icd_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	v1 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
)

var _ = svctestutil.DescribeNames(func(
	ctx SpecContext,
) svctestutil.Names[icd.Key, *icd.ICD] {
	// The suite holds a transaction of its own DB in each spec.
	db := openDB()
	svc, _ := openService(ctx, db, imex.NewService())
	return svctestutil.Names[icd.Key, *icd.ICD]{
		DB:   db,
		Kind: "an ICD",
		New: func(name string) *icd.ICD {
			return &icd.ICD{Key: uuid.New(), Name: name}
		},
		Name: func(e *icd.ICD) string { return e.Name },
		Create: func(ctx context.Context, tx gorp.Tx, e *icd.ICD, rename bool) error {
			return svc.NewWriter(tx).WithRenameIfTaken(rename).Create(ctx, e)
		},
		Rename: func(ctx context.Context, tx gorp.Tx, e *icd.ICD, name string) error {
			return svc.NewWriter(tx).Apply(ctx, e.Key, icd.NewSetAction(
				icd.SetPayload{Path: []string{"name"}, Value: name},
			))
		},
		NumberDuplicateNames: svc.NumberDuplicateNames,
		NameMigration:        v1.NameMigration,
		EmptyName:            "ICD",
	}
})
