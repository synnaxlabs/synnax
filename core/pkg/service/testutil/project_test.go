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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	. "github.com/synnaxlabs/synnax/pkg/service/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("CreateGroupInNewProject", func() {
	It("Should create a group whose parent is a new project", func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		groups := MustOpen(group.OpenService(ctx, group.ServiceConfig{
			DB:        db,
			NameRules: channeltestutil.NameRules(),
		}))
		projects := MustOpen(project.OpenService(ctx, project.ServiceConfig{DB: db}))
		g := CreateGroupInNewProject(ctx, db, projects, groups)
		Expect(g.Parent).ToNot(BeNil())
		var p project.Project
		Expect(projects.NewRetrieve().
			Where(project.MatchKeys(MustSucceed(project.KeyFromResourceID(*g.Parent)))).
			Entry(&p).
			Exec(ctx, db)).To(Succeed())
		Expect(p.Name).To(Equal("other"))
		Expect(*g.Parent).To(Equal(project.ResourceID(p.Key)))
		var res group.Group
		Expect(groups.NewRetrieve().
			Where(group.MatchKeys(g.Key)).
			Entry(&res).
			Exec(ctx, db)).To(Succeed())
		Expect(res.Name).To(Equal("in other"))
	})
})
