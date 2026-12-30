// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package label_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = svctestutil.DescribeNames(func(
	ctx SpecContext,
) svctestutil.Names[label.Key, *label.Label] {
	db := DeferClose(gorp.Wrap(memkv.New()))
	StartRun(db.Run)
	svc := MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: db}))
	return svctestutil.Names[label.Key, *label.Label]{
		DB:   db,
		Kind: "a label",
		New: func(name string) *label.Label {
			return &label.Label{Key: uuid.New(), Name: name, Color: fixed("#000000")}
		},
		Name: func(e *label.Label) string { return e.Name },
		Create: func(
			ctx context.Context,
			tx gorp.Tx,
			e *label.Label,
			rename bool,
		) error {
			return svc.NewWriter(tx).WithRenameIfTaken(rename).Create(ctx, e)
		},
		Rename: func(
			ctx context.Context,
			tx gorp.Tx,
			e *label.Label,
			name string,
		) error {
			return svc.NewWriter(tx).Apply(ctx, e.Key, label.NewSetAction(
				label.SetPayload{Path: []string{"name"}, Value: name},
			))
		},
		NumberDuplicateNames: svc.NumberDuplicateNames,
	}
})
