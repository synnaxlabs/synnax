// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package lineplot_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	v11 "github.com/synnaxlabs/synnax/pkg/service/lineplot/versions/v11"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/defaults"
)

var _ = svctestutil.DescribeNames(func(
	_ SpecContext,
) svctestutil.Names[lineplot.Key, *lineplot.LinePlot] {
	return svctestutil.Names[lineplot.Key, *lineplot.LinePlot]{
		DB:   db,
		Kind: "a line plot",
		New: func(name string) *lineplot.LinePlot {
			return new(defaults.Fill(lineplot.LinePlot{
				Key: uuid.New(), Name: name, Project: &proj.Key,
			}))
		},
		Name: func(e *lineplot.LinePlot) string { return e.Name },
		Create: func(
			ctx context.Context,
			tx gorp.Tx,
			e *lineplot.LinePlot,
			rename bool,
		) error {
			return svc.NewWriter(tx).WithRenameIfTaken(rename).Create(ctx, e)
		},
		Rename: func(
			ctx context.Context,
			tx gorp.Tx,
			e *lineplot.LinePlot,
			name string,
		) error {
			_, err := svc.NewWriter(tx).Apply(ctx, e.Key, lineplot.NewSetAction(
				lineplot.SetPayload{Path: []string{"name"}, Value: name},
			))
			return err
		},
		NumberDuplicateNames: svc.NumberDuplicateNames,
		NameMigration:        v11.NameMigration,
		EmptyName:            "Line plot",
	}
})
