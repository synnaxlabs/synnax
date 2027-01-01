// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package scale_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = svctestutil.DescribeNames(func(
	ctx SpecContext,
) svctestutil.Names[scale.Key, *scale.Scale] {
	db := DeferClose(gorp.Wrap(memkv.New()))
	StartRun(db.Run)
	svc := MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: db}))
	return svctestutil.Names[scale.Key, *scale.Scale]{
		DB:   db,
		Kind: "a scale",
		New: func(name string) *scale.Scale {
			return &scale.Scale{Key: uuid.New(), Name: name, Curve: line}
		},
		Name: func(s *scale.Scale) string { return s.Name },
		Create: func(
			ctx context.Context,
			tx gorp.Tx,
			s *scale.Scale,
			rename bool,
		) error {
			return createOne(ctx, svc.NewWriter(tx).WithRenameIfTaken(rename), s)
		},
		Rename: func(
			ctx context.Context,
			tx gorp.Tx,
			s *scale.Scale,
			name string,
		) error {
			return svc.NewWriter(tx).Apply(ctx, s.Key, scale.NewSetAction(
				scale.SetPayload{Path: []string{"name"}, Value: name},
			))
		},
		AnyName: true,
	}
})
