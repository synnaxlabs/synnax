// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel_test

import (
	"slices"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Channels in projects", func() {
	var (
		stand3, stand4       project.Project
		pressure, facility   string
		pt                   string
		in3, in4, atFacility channel.Channel
	)
	createProject := func(ctx SpecContext) project.Project {
		GinkgoHelper()
		p := project.Project{Key: uuid.New(), Name: UniqueChannelName()}
		Expect(gorp.WrapWriter[project.Key, *project.Project](db).Set(ctx, &p)).
			To(Succeed())
		return p
	}
	// folder stores a channel folder with no check, since the Writer takes none at the
	// top of a project.
	folder := func(ctx SpecContext, name string, parent *resource.ID) group.Group {
		GinkgoHelper()
		g := group.Group{
			Key: uuid.New(), Name: name, Scope: resource.TypeChannel, Parent: parent,
		}
		Expect(gorp.WrapWriter[group.Key, *group.Group](db).Set(ctx, &g)).To(Succeed())
		return g
	}
	create := func(ctx SpecContext, name string, g group.Group) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name: name, DataType: telem.Float32T, Virtual: true, Group: &g.Key,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	path := func(names ...string) string { return strings.Join(names, ".") }
	refuse := func(ids ...resource.ID) func(resource.ID) bool {
		return func(id resource.ID) bool { return !slices.Contains(ids, id) }
	}
	BeforeEach(func(ctx SpecContext) {
		stand3, stand4 = createProject(ctx), createProject(ctx)
		pressure, facility = UniqueChannelName(), UniqueChannelName()
		pt = UniqueChannelName()
		in3 = create(ctx, pt, folder(ctx, pressure, new(stand3.ResourceID())))
		in4 = create(ctx, pt, folder(ctx, pressure, new(stand4.ResourceID())))
		atFacility = create(ctx, pt, folder(ctx, facility, nil))
	})

	Describe("KeysByPaths", func() {
		It("Should read a path from the top of the project", func(ctx SpecContext) {
			paths := []string{path(pressure, pt)}
			Expect(svc.KeysByPaths(ctx, db, nil, &stand3.Key, paths)).
				To(Equal(channel.Keys{in3.Key()}))
			Expect(svc.KeysByPaths(ctx, db, nil, &stand4.Key, paths)).
				To(Equal(channel.Keys{in4.Key()}))
		})

		It("Should read a Core-wide path from a project and with no project", func(
			ctx SpecContext,
		) {
			paths := []string{path(facility, pt)}
			Expect(svc.KeysByPaths(ctx, db, nil, &stand3.Key, paths)).
				To(Equal(channel.Keys{atFacility.Key()}))
			Expect(svc.KeysByPaths(ctx, db, nil, nil, paths)).
				To(Equal(channel.Keys{atFacility.Key()}))
		})

		It("Should find a path that one project holds with no project", func(
			ctx SpecContext,
		) {
			sensors := folder(ctx, UniqueChannelName(), new(stand4.ResourceID()))
			inner := folder(ctx, "inner", new(sensors.ResourceID()))
			ch := create(ctx, pt, inner)
			Expect(svc.KeysByPaths(ctx, db, nil, nil, []string{
				path(sensors.Name, inner.Name, pt),
			})).To(Equal(channel.Keys{ch.Key()}))
		})

		It("Should name each project that holds a path when no project is given", func(
			ctx SpecContext,
		) {
			names := []string{stand3.Name, stand4.Name}
			slices.Sort(names)
			Expect(svc.KeysByPaths(ctx, db, nil, nil, []string{path(pressure, pt)})).
				Error().To(SatisfyAll(
				MatchError(query.ErrMultipleFound),
				MatchError(
					"multiple channels found at "+path(pressure, pt)+
						": one in project "+names[0]+" and one in project "+names[1]+
						". Name a project to get one of them.",
				),
			))
		})

		It("Should not name a project that the subject cannot see", func(
			ctx SpecContext,
		) {
			paths := []string{path(pressure, pt)}
			Expect(svc.KeysByPaths(
				ctx, db, refuse(stand4.ResourceID()), nil, paths,
			)).Error().To(MatchError(
				"multiple channels found at " + paths[0] + ": one in project " +
					stand3.Name + " and one in another project. " +
					"Name a project to get one of them.",
			))
			Expect(svc.KeysByPaths(
				ctx, db, refuse(stand3.ResourceID(), stand4.ResourceID()), nil, paths,
			)).Error().To(MatchError(
				"multiple channels found at " + paths[0] + ": 2 in other projects. " +
					"Name a project to get one of them.",
			))
		})

		It("Should find the one channel at a path that the subject can see", func(
			ctx SpecContext,
		) {
			Expect(svc.KeysByPaths(
				ctx, db, refuse(in4.ResourceID()), nil, []string{path(pressure, pt)},
			)).To(Equal(channel.Keys{in3.Key()}))
		})

		It("Should name the project of each path when a path is missing", func(
			ctx SpecContext,
		) {
			missing := path(UniqueChannelName(), pt)
			shown := []string{
				path(facility, pt),
				path(pressure, pt) + " in project " + stand3.Name,
				path(pressure, pt) + " in another project",
			}
			slices.Sort(shown)
			Expect(svc.KeysByPaths(
				ctx,
				db,
				refuse(stand4.ResourceID()),
				&stand3.Key,
				[]string{missing},
			)).Error().To(SatisfyAll(
				MatchError(query.ErrNotFound),
				MatchError(
					missing+" does not exist. Did you mean "+
						strings.Join(shown, ", ")+"?",
				),
			))
		})

		It("Should not find a path that only another project holds", func(
			ctx SpecContext,
		) {
			other := createProject(ctx)
			Expect(svc.KeysByPaths(
				ctx, db, nil, &other.Key, []string{path(pressure, pt)},
			)).Error().To(MatchError(query.ErrNotFound))
		})
	})

	Describe("InUnit", func() {
		find := func(
			ctx SpecContext,
			q channel.Retrieve,
			paths ...string,
		) []channel.Key {
			GinkgoHelper()
			var chs []channel.Channel
			Expect(q.Where(channel.MatchPaths(paths...)).Entries(&chs).Exec(ctx, db)).
				To(Succeed())
			return channel.KeysFromChannels(chs)
		}

		It("Should match a path in every unit without it", func(ctx SpecContext) {
			Expect(
				find(ctx, svc.NewRetrieve(), path(pressure, pt), path(facility, pt)),
			).
				To(ConsistOf(in3.Key(), in4.Key(), atFacility.Key()))
		})

		It("Should match a path in the project and in the Core-wide part", func(
			ctx SpecContext,
		) {
			Expect(find(
				ctx,
				svc.NewRetrieve().InUnit(stand3.Key),
				path(pressure, pt),
				path(facility, pt),
			)).To(ConsistOf(in3.Key(), atFacility.Key()))
		})

		It("Should match a path in the Core-wide part alone for zero", func(
			ctx SpecContext,
		) {
			Expect(find(
				ctx,
				svc.NewRetrieve().InUnit(uuid.Nil()),
				path(pressure, pt),
				path(facility, pt),
			)).To(ConsistOf(atFacility.Key()))
		})

		It("Should apply after Where", func(ctx SpecContext) {
			var chs []channel.Channel
			Expect(svc.NewRetrieve().
				Where(channel.MatchPaths(path(pressure, pt))).
				InUnit(stand4.Key).
				Entries(&chs).
				Exec(ctx, db)).To(Succeed())
			Expect(channel.KeysFromChannels(chs)).To(ConsistOf(in4.Key()))
		})
	})

	Describe("CheckProject", func() {
		It("Should accept a project that the subject can see", func(ctx SpecContext) {
			Expect(channel.CheckProject(ctx, db, nil, stand3.Key)).To(Succeed())
			Expect(channel.CheckProject(
				ctx, db, refuse(stand4.ResourceID()), stand3.Key,
			)).To(Succeed())
		})

		DescribeTable(
			"Should refuse a project that does not exist for the subject",
			func(ctx SpecContext, key func() project.Key) {
				Expect(channel.CheckProject(
					ctx, db, refuse(stand4.ResourceID()), key(),
				)).To(SatisfyAll(
					MatchError(query.ErrNotFound),
					MatchError("project "+key().String()+" not found"),
				))
			},
			Entry("no project has the key", func() project.Key {
				return uuid.MustParse("5f0c3f5e-6a8b-4d5c-9a55-0c5c0d7f1e11")
			}),
			Entry("the zero key", uuid.Nil),
			Entry(
				"the subject cannot see it",
				func() project.Key { return stand4.Key },
			),
		)
	})

	It("Should return the project of each path", func(ctx SpecContext) {
		paths := MustSucceed(channel.Paths(ctx, db, []channel.Channel{in3, atFacility}))
		Expect(paths[0].Project).To(Equal(stand3.Key))
		Expect(paths[1].Project).To(Equal(uuid.Nil()))
	})

	It("Should give no vacant place in a folder that only a project holds", func(
		ctx SpecContext,
	) {
		_, found := MustSucceed2(svc.VacantPlace(ctx, db, path(pressure, "pt_02")))
		Expect(found).To(BeFalse())
	})
})
