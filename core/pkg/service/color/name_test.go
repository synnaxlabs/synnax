// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package color_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/gorp"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	v1 "github.com/synnaxlabs/synnax/pkg/service/color/versions/v1"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	xcolor "github.com/synnaxlabs/x/color"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = svctestutil.DescribeNames(func(
	ctx SpecContext,
) svctestutil.Names[color.Key, *color.Named] {
	db := DeferClose(gorp.Wrap(memkv.New()))
	StartRun(db.Run)
	svc := MustOpen(color.OpenService(ctx, color.ServiceConfig{
		DB:    db,
		Group: channeltestutil.OpenGroups(ctx, db),
	}))
	return svctestutil.Names[color.Key, *color.Named]{
		DB:   db,
		Kind: "a color",
		New: func(name string) *color.Named {
			return &color.Named{
				Key:   uuid.New(),
				Name:  name,
				Light: xcolor.Color{A: 255},
			}
		},
		Name: func(e *color.Named) string { return e.Name },
		Create: func(
			ctx context.Context,
			tx gorp.Tx,
			e *color.Named,
			rename bool,
		) error {
			return svc.NewWriter(tx).WithRenameIfTaken(rename).Create(ctx, e)
		},
		Rename: func(
			ctx context.Context,
			tx gorp.Tx,
			e *color.Named,
			name string,
		) error {
			_, err := svc.NewWriter(tx).Apply(ctx, e.Key, color.NewSetAction(
				color.SetPayload{Path: []string{"name"}, Value: name},
			))
			return err
		},
		NumberDuplicateNames: svc.NumberDuplicateNames,
		NameMigration:        v1.NameMigration,
		EmptyName:            "Color",
	}
})
