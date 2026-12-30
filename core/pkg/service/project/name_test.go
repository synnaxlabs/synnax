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
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	v4 "github.com/synnaxlabs/synnax/pkg/service/project/versions/v4"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
)

var _ = svctestutil.DescribeNames(func(
	_ SpecContext,
) svctestutil.Names[project.Key, *project.Project] {
	return svctestutil.Names[project.Key, *project.Project]{
		DB:   db,
		Kind: "a project",
		New: func(name string) *project.Project {
			return &project.Project{Key: uuid.New(), Name: name}
		},
		Name: func(e *project.Project) string { return e.Name },
		Create: func(
			ctx context.Context,
			tx gorp.Tx,
			e *project.Project,
			rename bool,
		) error {
			return svc.NewWriter(tx).WithRenameIfTaken(rename).Create(ctx, e)
		},
		Rename: func(
			ctx context.Context,
			tx gorp.Tx,
			e *project.Project,
			name string,
		) error {
			return svc.NewWriter(tx).Apply(ctx, e.Key, project.NewSetAction(
				project.SetPayload{Path: []string{"name"}, Value: name},
			))
		},
		NumberDuplicateNames: svc.NumberDuplicateNames,
		NameMigration:        v4.NameMigration,
		EmptyName:            "Project",
	}
})
