// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package project_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/handle"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = svctestutil.DescribeHandles(func(
	_ SpecContext,
) svctestutil.Handles[project.Key, *project.Project] {
	tx := DeferClose(db.OpenTx())
	return svctestutil.Handles[project.Key, *project.Project]{
		Tx: tx,
		New: func(name string, h handle.Handle) *project.Project {
			return &project.Project{Key: uuid.New(), Name: name, Handle: h}
		},
		Handle: func(e *project.Project) handle.Handle { return e.Handle },
		Create: func(ctx context.Context, e *project.Project, rename bool) error {
			return svc.NewWriter(tx).WithRenameIfTaken(rename).Create(ctx, e)
		},
		Set: func(
			ctx context.Context,
			key project.Key,
			field string,
			value any,
		) error {
			return svc.NewWriter(tx).Apply(ctx, key, project.NewSetAction(
				project.SetPayload{Path: []string{field}, Value: value},
			))
		},
		Matched: func(
			ctx context.Context,
			where filter.String,
		) ([]*project.Project, error) {
			match, err := project.MatchWhere(project.Where{Handle: &where})
			if err != nil {
				return nil, err
			}
			var es []project.Project
			err = svc.NewRetrieve().Where(match).Entries(&es).Exec(ctx, tx)
			return lo.ToSlicePtr(es), err
		},
		FillHandles: svc.FillHandles,
	}
})
