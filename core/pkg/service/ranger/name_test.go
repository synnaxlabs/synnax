// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ranger_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	v5 "github.com/synnaxlabs/synnax/pkg/service/ranger/versions/v5"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/telem"
)

var _ = svctestutil.DescribeNames(func(
	ctx SpecContext,
) svctestutil.Names[ranger.Key, *ranger.Range] {
	return svctestutil.Names[ranger.Key, *ranger.Range]{
		DB:          db,
		SharedNames: true,
		New: func(name string) *ranger.Range {
			return &ranger.Range{
				Key:       uuid.New(),
				Name:      name,
				TimeRange: telem.TimeRange{Start: 1, End: 2},
			}
		},
		Name: func(e *ranger.Range) string { return e.Name },
		Create: func(ctx context.Context, tx gorp.Tx, e *ranger.Range, _ bool) error {
			return svc.NewWriter(tx).Create(ctx, e)
		},
		Rename: func(ctx context.Context, tx gorp.Tx, e *ranger.Range, name string) error {
			return svc.NewWriter(tx).Apply(ctx, e.Key, ranger.NewSetAction(
				ranger.SetPayload{Path: []string{"name"}, Value: name},
			))
		},
		NameMigration: v5.NameMigration,
		EmptyName:     "Range",
	}
})
