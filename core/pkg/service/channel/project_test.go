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
	"encoding/json/v2"
	"slices"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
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
	// folder stores a channel folder with no check, since the suite holds no group
	// service.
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
	// tryCreate creates ch, a virtual channel, with opts.
	tryCreate := func(
		ctx SpecContext,
		ch *channel.Channel,
		opts ...channel.CreateOption,
	) error {
		ch.DataType, ch.Virtual = telem.Float32T, true
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, ch, opts...)
		})
	}
	// createTop creates a channel at the top of p.
	createTop := func(
		ctx SpecContext,
		name string,
		p project.Project,
	) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{Name: name, Project: &p.Key}
		Expect(tryCreate(ctx, &ch)).To(Succeed())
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

	Describe("MatchGlobal", func() {
		It("Should match the channels in no project, or in one", func(
			ctx SpecContext,
		) {
			match := func(global bool) channel.Keys {
				GinkgoHelper()
				var channels []channel.Channel
				Expect(svc.NewRetrieve().
					Where(channel.MatchNames(pt)).
					Where(channel.MatchGlobal(global)).
					Entries(&channels).
					Exec(ctx, db)).To(Succeed())
				return channel.KeysFromChannels(channels)
			}
			Expect(match(true)).To(ConsistOf(atFacility.Key()))
			Expect(match(false)).To(ConsistOf(in3.Key(), in4.Key()))
		})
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

	Describe("LinkReader", func() {
		read := func(r *channel.LinkReader, path string) channel.Key {
			GinkgoHelper()
			var v linkHolder
			Expect(json.Unmarshal([]byte(`{"channel": "`+path+`"}`), &v, r.Options())).
				To(Succeed())
			return v.Channel
		}

		It("Should read a path as a record of the project does", func(ctx SpecContext) {
			for p, in := range map[project.Key]channel.Channel{
				stand3.Key: in3, stand4.Key: in4,
			} {
				r := svc.NewLinkReader(ctx, db, p, nil)
				Expect(read(r, path(pressure, pt))).To(Equal(in.Key()))
				Expect(read(r, path(facility, pt))).To(Equal(atFacility.Key()))
				Expect(r.Err()).To(Succeed())
			}
		})

		It("Should miss a path in a project for a global record", func(
			ctx SpecContext,
		) {
			r := svc.NewLinkReader(ctx, db, uuid.Nil(), nil)
			Expect(read(r, path(facility, pt))).To(Equal(atFacility.Key()))
			Expect(read(r, path(pressure, pt))).To(BeZero())
			Expect(r.Err()).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("no channel is at %q", path(pressure, pt))),
			))
		})
	})

	Describe("PlaceTexts", func() {
		placeTexts := func(
			ctx SpecContext,
			allowed func(resource.ID) bool,
			channels ...channel.Channel,
		) []string {
			GinkgoHelper()
			paths := MustSucceed(channel.Paths(ctx, db, channels))
			return MustSucceed(channel.PlaceTexts(ctx, db, allowed, paths))
		}

		It("Should name the project after a path in one", func(ctx SpecContext) {
			Expect(placeTexts(ctx, nil, in3, atFacility, in4)).To(Equal([]string{
				path(pressure, pt) + " in project " + stand3.Name,
				path(facility, pt),
				path(pressure, pt) + " in project " + stand4.Name,
			}))
		})

		It("Should not name a project that the subject cannot see", func(
			ctx SpecContext,
		) {
			Expect(placeTexts(ctx, refuse(stand4.ResourceID()), in4)).
				To(Equal([]string{path(pressure, pt) + " in another project"}))
		})
	})

	It("Should return the project of each path", func(ctx SpecContext) {
		top := createTop(ctx, UniqueChannelName(), stand4)
		paths := MustSucceed(
			channel.Paths(ctx, db, []channel.Channel{in3, atFacility, top}),
		)
		Expect(paths[0].Project).To(Equal(stand3.Key))
		Expect(paths[1].Project).To(Equal(uuid.Nil()))
		Expect(paths[2]).To(Equal(channel.Path{Project: stand4.Key, Name: top.Name}))
	})

	Describe("MoveToTop", func() {
		moveToTop := func(
			ctx SpecContext,
			p *project.Key,
			keys ...channel.Key,
		) error {
			return db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).MoveToTop(ctx, p, keys...)
			})
		}
		stored := func(ctx SpecContext, k channel.Key) channel.Channel {
			GinkgoHelper()
			var ch channel.Channel
			Expect(svc.NewRetrieve().
				Where(channel.MatchKeys(k)).
				Entry(&ch).
				Exec(ctx, db)).To(Succeed())
			return ch
		}

		It("Should move channels out of their folders to Global and to a project", func(
			ctx SpecContext,
		) {
			inner := create(
				ctx,
				UniqueChannelName(),
				folder(ctx, UniqueChannelName(), new(stand3.ResourceID())),
			)
			top := createTop(ctx, UniqueChannelName(), stand3)
			for _, p := range []*project.Key{nil, &stand4.Key, &stand3.Key} {
				Expect(moveToTop(ctx, p, inner.Key(), top.Key())).To(Succeed())
				for _, k := range []channel.Key{inner.Key(), top.Key()} {
					Expect(stored(ctx, k).Group).To(BeNil())
					Expect(stored(ctx, k).Project).To(Equal(p))
				}
			}
		})

		It("Should refuse a name that another channel at the top holds", func(
			ctx SpecContext,
		) {
			held := createTop(ctx, UniqueChannelName(), stand4)
			ch := createTop(ctx, held.Name, stand3)
			Expect(moveToTop(ctx, &stand4.Key, ch.Key())).To(MatchError(
				"0.name: a channel named " + held.Name + " already exists",
			))
			Expect(moveToTop(ctx, nil, ch.Key())).To(MatchError(
				"0.name: a channel named " + held.Name +
					" already exists in a project",
			))
			Expect(stored(ctx, ch.Key()).Project).To(Equal(&stand3.Key))
		})

		It("Should fail for a channel that does not exist", func(ctx SpecContext) {
			Expect(moveToTop(ctx, nil, distchannel.NewKey(1, 987654))).
				To(MatchError(query.ErrNotFound))
		})
	})

	Describe("Writes at the top of a project", func() {
		var name string
		BeforeEach(func() { name = UniqueChannelName() })

		It("Should keep one channel of a name in each project", func(ctx SpecContext) {
			ch3, ch4 := createTop(ctx, name, stand3), createTop(ctx, name, stand4)
			Expect(svc.KeysByPaths(ctx, db, nil, &stand3.Key, []string{name})).
				To(Equal(channel.Keys{ch3.Key()}))
			Expect(svc.KeysByPaths(ctx, db, nil, &stand4.Key, []string{name})).
				To(Equal(channel.Keys{ch4.Key()}))
		})

		DescribeTable(
			"Should refuse a second channel of a name that the place cannot hold",
			func(ctx SpecContext, first, second func() *project.Key) {
				Expect(tryCreate(ctx, &channel.Channel{
					Name: name, Project: first(),
				})).To(Succeed())
				Expect(tryCreate(ctx, &channel.Channel{
					Name: name, Project: second(),
				})).To(MatchError(validate.ErrValidation))
			},
			Entry(
				"in one project",
				func() *project.Key { return &stand3.Key },
				func() *project.Key { return &stand3.Key },
			),
			Entry(
				"in Global after a project",
				func() *project.Key { return &stand3.Key },
				func() *project.Key { return nil },
			),
			Entry(
				"in a project after Global",
				func() *project.Key { return nil },
				func() *project.Key { return &stand3.Key },
			),
		)

		It("Should take two channels of a name for two projects in one create", func(
			ctx SpecContext,
		) {
			channels := []channel.Channel{
				{
					Name:     name,
					DataType: telem.Float32T,
					Virtual:  true,
					Project:  &stand3.Key,
				},
				{
					Name:     name,
					DataType: telem.Float32T,
					Virtual:  true,
					Project:  &stand4.Key,
				},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).CreateMany(ctx, &channels)
			})).To(Succeed())
			Expect(channels[0].Key()).ToNot(Equal(channels[1].Key()))
		})

		It("Should find the channel of the project by name", func(ctx SpecContext) {
			ch3 := createTop(ctx, name, stand3)
			found := channel.Channel{Name: name, Project: &stand3.Key}
			Expect(tryCreate(ctx, &found, channel.RetrieveIfNameExists())).
				To(Succeed())
			Expect(found.Key()).To(Equal(ch3.Key()))
			made := channel.Channel{Name: name, Project: &stand4.Key}
			Expect(tryCreate(ctx, &made, channel.RetrieveIfNameExists())).
				To(Succeed())
			Expect(made.Key()).ToNot(Equal(ch3.Key()))
			Expect(made.Project).To(HaveValue(Equal(stand4.Key)))
		})

		It("Should refuse a rename onto a name of the same project only", func(
			ctx SpecContext,
		) {
			createTop(ctx, name, stand3)
			other3 := createTop(ctx, UniqueChannelName(), stand3)
			other4 := createTop(ctx, UniqueChannelName(), stand4)
			rename := func(ch channel.Channel) error {
				return db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Rename(ctx, ch.Key(), name, false)
				})
			}
			Expect(rename(other3)).To(MatchError(validate.ErrValidation))
			Expect(rename(other4)).To(Succeed())
		})
	})

	It("Should refuse a create that names another project than its group", func(
		ctx SpecContext,
	) {
		name := UniqueChannelName()
		ch := channel.Channel{Name: name, Group: in3.Group, Project: &stand4.Key}
		Expect(tryCreate(ctx, &ch)).To(MatchError(SatisfyAll(
			ContainSubstring("0.group"),
			ContainSubstring(
				"group %s is not in project %s", *in3.Group, stand4.Key,
			),
		)))
		Expect(svc.NewRetrieve().
			Where(channel.MatchNames(name)).
			Exists(ctx, db)).To(BeFalse())
	})

	It("Should take a create that names the project of its group", func(
		ctx SpecContext,
	) {
		ch := channel.Channel{
			Name: UniqueChannelName(), Group: in3.Group, Project: &stand3.Key,
		}
		Expect(tryCreate(ctx, &ch)).To(Succeed())
		Expect(ch.Project).To(HaveValue(Equal(stand3.Key)))
	})

	It("Should give no vacant place in a folder that only a project holds", func(
		ctx SpecContext,
	) {
		_, found := MustSucceed2(svc.VacantPlace(ctx, db, path(pressure, "pt_02")))
		Expect(found).To(BeFalse())
	})
})
