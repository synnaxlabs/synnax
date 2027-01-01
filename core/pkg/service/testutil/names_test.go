// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	v4 "github.com/synnaxlabs/synnax/pkg/service/project/versions/v4"
	. "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/view"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

func newProject(name string) *project.Project {
	return &project.Project{Key: uuid.New(), Name: name}
}

func projectName(p *project.Project) string { return p.Name }

var _ = DescribeNames(func(ctx SpecContext) Names[project.Key, *project.Project] {
	db := DeferClose(gorp.Wrap(memkv.New()))
	StartRun(db.Run)
	svc := MustOpen(project.OpenService(ctx, project.ServiceConfig{DB: db}))
	return Names[project.Key, *project.Project]{
		DB:   db,
		Kind: "a project",
		New:  newProject,
		Name: projectName,
		Create: func(
			ctx context.Context,
			tx gorp.Tx,
			p *project.Project,
			renameIfTaken bool,
		) error {
			return svc.NewWriter(tx).WithRenameIfTaken(renameIfTaken).Create(ctx, p)
		},
		Rename: func(
			ctx context.Context,
			tx gorp.Tx,
			p *project.Project,
			name string,
		) error {
			return svc.NewWriter(tx).Apply(ctx, p.Key, project.NewSetAction(
				project.SetPayload{Path: []string{"name"}, Value: name},
			))
		},
		NumberDuplicateNames: svc.NumberDuplicateNames,
	}
})

// Two views can have one name.
var _ = DescribeNames(func(ctx SpecContext) Names[view.Key, *view.View] {
	db := DeferClose(gorp.Wrap(memkv.New()))
	StartRun(db.Run)
	svc := MustOpen(view.OpenService(ctx, view.ServiceConfig{DB: db}))
	return Names[view.Key, *view.View]{
		DB:          db,
		SharedNames: true,
		New: func(name string) *view.View {
			return &view.View{Variant: view.StatusView{
				Base: view.Base{Key: uuid.New(), Name: name},
				Sort: view.StatusSortSeverity,
			}}
		},
		Name: func(v *view.View) string { return v.Base().Name },
		Create: func(ctx context.Context, tx gorp.Tx, v *view.View, _ bool) error {
			return svc.NewWriter(tx).Create(ctx, v)
		},
	}
})

var _ = DescribeNameMigration(v4.NameMigration, "Project", newProject, projectName)
