// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	groupv1 "github.com/synnaxlabs/synnax/pkg/service/group/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/panel"
	panelversions "github.com/synnaxlabs/synnax/pkg/service/panel/versions"
	panelv1 "github.com/synnaxlabs/synnax/pkg/service/panel/versions/v1"
	panelv5 "github.com/synnaxlabs/synnax/pkg/service/panel/versions/v5"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	projectversions "github.com/synnaxlabs/synnax/pkg/service/project/versions"
	projectv3 "github.com/synnaxlabs/synnax/pkg/service/project/versions/v3"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Project folder upgrade", func() {
	It("Should delete the project folders of a v0.62 store and report each one",
		func(ctx SpecContext) {
			n := testutil.NewNode(ctx)
			p1 := projectv3.Project{Key: uuid.New(), Name: "Stand"}
			projectGroup := func(name string, parent resource.ID) groupv1.Group {
				return groupv1.Group{
					Key:    uuid.New(),
					Name:   name,
					Scope:  resource.TypeProject,
					Parent: &parent,
				}
			}
			rigs := groupv1.Group{
				Key:   uuid.New(),
				Name:  "Rigs",
				Scope: resource.TypeProject,
			}
			oldRigs := projectGroup("Old rigs", group.ResourceID(rigs.Key))
			plots := projectGroup("Plots", project.ResourceID(p1.Key))
			channels := folder("Sensors")
			storeV062(
				ctx,
				n,
				[]string{"pressure"},
				func([]channelv1.Channel) {},
				rigs,
				oldRigs,
				plots,
				channels,
			)
			p1.Group = &rigs.Key
			p2 := projectv3.Project{Key: uuid.New(), Name: "Bench", Group: &oldRigs.Key}
			markAppliedBefore(
				ctx,
				n.DB,
				"Project",
				projectversions.Migrations,
				"v63_drop_project_group",
			)
			Expect(gorp.WrapWriter[projectv3.Key, *projectv3.Project](n.DB).
				Set(ctx, &p1, &p2)).To(Succeed())
			markAppliedBefore(
				ctx,
				n.DB,
				"Panel",
				panelversions.Migrations,
				"v63_color_ref",
			)
			grouped := panelv5.Panel{
				Key:     uuid.New(),
				Name:    "Controls",
				Root:    panelv1.Node{Variant: panelv1.LeafNode{Tabs: []panelv1.Tab{}}},
				Group:   &plots.Key,
				Project: &p1.Key,
			}
			Expect(gorp.WrapWriter[panelv5.Key, *panelv5.Panel](n.DB).
				Set(ctx, &grouped)).To(Succeed())
			l := MustOpenContext(layer.Open(ctx, n))

			By("Keeping each project at the top of the project list")
			var projects []project.Project
			Expect(l.Project.NewRetrieve().Entries(&projects).Exec(ctx, n.DB)).
				To(Succeed())
			Expect(projects).To(ConsistOf(
				project.Project{Key: p1.Key, Name: "Stand"},
				project.Project{Key: p2.Key, Name: "Bench"},
			))

			By("Deleting the project folders and keeping every other group")
			var groups []group.Group
			Expect(l.Group.NewRetrieve().Entries(&groups).Exec(ctx, n.DB)).
				To(Succeed())
			Expect(lo.Map(groups, func(g group.Group, _ int) group.Key {
				return g.Key
			})).To(ContainElements(plots.Key, channels.Key))
			Expect(lo.Map(groups, func(g group.Group, _ int) group.Key {
				return g.Key
			})).NotTo(ContainElements(rigs.Key, oldRigs.Key))

			By("Writing a warning status for each project folder")
			var statuses []status.Status[any]
			Expect(l.Status.NewRetrieve[any]().
				Entries(&statuses).
				Exec(ctx, n.DB)).To(Succeed())
			type report struct{ name, description string }
			var reports []report
			for _, s := range statuses {
				if s.Message == "Removed project folder" {
					Expect(s.Variant).To(Equal(status.VariantWarning))
					reports = append(reports, report{s.Name, s.Description})
				}
			}
			const description = "Synnax no longer keeps projects in folders. The " +
				"projects in this folder now sit at the top of the project list."
			Expect(reports).To(ConsistOf(
				report{name: "Rigs", description: description},
				report{name: "Old rigs", description: description},
			))

			By("Taking the panel out of its group and keeping it in its project")
			var stored panel.Panel
			Expect(l.Panel.NewRetrieve().
				Where(panel.MatchKeys(grouped.Key)).
				Entry(&stored).
				Exec(ctx, n.DB)).To(Succeed())
			Expect(stored.Project).To(HaveValue(Equal(p1.Key)))
			var held []resource.ID
			Expect(n.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
				held, err = l.Group.Children(ctx, snap, plots.Key)
				return err
			})).To(Succeed())
			Expect(held).To(BeEmpty())
		},
	)
})
