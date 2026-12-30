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
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/handle"
)

var _ = svctestutil.DescribeHandles(func(
	_ SpecContext,
) svctestutil.Handles[project.Key, *project.Project] {
	return svctestutil.Handles[project.Key, *project.Project]{
		DB: db,
		New: func(name string, h handle.Handle) *project.Project {
			return &project.Project{Key: uuid.New(), Name: name, Handle: h}
		},
		Handle: func(e *project.Project) handle.Handle { return e.Handle },
		Create: func(ctx context.Context, tx gorp.Tx, e *project.Project) error {
			return svc.NewWriter(tx).Create(ctx, e)
		},
		Stored: func(
			ctx context.Context,
			tx gorp.Tx,
			key project.Key,
		) (*project.Project, error) {
			var e project.Project
			err := svc.NewRetrieve().
				Where(project.MatchKeys(key)).
				Entry(&e).
				Exec(ctx, tx)
			return &e, err
		},
		Matched: func(
			ctx context.Context,
			tx gorp.Tx,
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
