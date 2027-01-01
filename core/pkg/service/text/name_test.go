// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package text_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/gorp"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/text"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = svctestutil.DescribeNames(func(
	ctx SpecContext,
) svctestutil.Names[text.Key, *text.Style] {
	db := DeferClose(gorp.Wrap(memkv.New()))
	StartRun(db.Run)
	svc := MustOpen(text.OpenService(ctx, text.ServiceConfig{DB: db}))
	return svctestutil.Names[text.Key, *text.Style]{
		DB:      db,
		Kind:    "a text style",
		AnyName: true,
		New: func(name string) *text.Style {
			return &text.Style{Key: uuid.New(), Name: name, Size: 16, Weight: 600}
		},
		Name: func(s *text.Style) string { return s.Name },
		Create: func(
			ctx context.Context,
			tx gorp.Tx,
			s *text.Style,
			rename bool,
		) error {
			return createOne(ctx, svc.NewWriter(tx).WithRenameIfTaken(rename), s)
		},
		Rename: func(
			ctx context.Context,
			tx gorp.Tx,
			s *text.Style,
			name string,
		) error {
			return svc.NewWriter(tx).Apply(ctx, s.Key, text.NewSetAction(
				text.SetPayload{Path: []string{"name"}, Value: name},
			))
		},
	}
})
