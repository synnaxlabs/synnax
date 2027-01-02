// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package runtime_test

import (
	"context"
	"fmt"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/license"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// newProject creates a project with the given name on c.
func newProject(ctx context.Context, c testutil.Core, name string) project.Key {
	GinkgoHelper()
	p := project.Project{Name: name}
	Expect(c.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return c.Project.NewWriter(tx).Create(ctx, &p)
	})).To(Succeed())
	return p.Key
}

// newFolder creates a folder of channels with the given name in the record in on c, or
// at the top of Global without one.
func newFolder(
	ctx context.Context,
	c testutil.Core,
	name string,
	in *resource.ID,
) group.Key {
	GinkgoHelper()
	g := group.Group{Name: name, Scope: resource.TypeChannel, Parent: in}
	Expect(c.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return c.Group.NewWriter(tx).Create(ctx, &g)
	})).To(Succeed())
	return g.Key
}

// newChannel creates ch, a stored int64 channel, on c.
func newChannel(
	ctx context.Context,
	c testutil.Core,
	ch channel.Channel,
) channel.Key {
	GinkgoHelper()
	ch.DataType = telem.Int64T
	Expect(c.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return c.Channel.NewWriter(tx).Create(ctx, &ch)
	})).To(Succeed())
	return ch.Key()
}

var _ = Describe("Placement", func() {
	var (
		here  *sender
		other testutil.Core
		line  link.Key
		// engine is a project here with the channel p_01 in its folder Tanks.
		engine project.Key
		tanks  group.Key
		p01    channel.Key
	)
	BeforeEach(func(ctx SpecContext) {
		here, other = serveSender(ctx, "Core A"), testutil.Serve(ctx, "Core B")
		line = here.linkTo(ctx, other, "Core B")
		engine = newProject(ctx, here.Core, "Engine 1.2")
		tanks = newFolder(ctx, here.Core, "Tanks", new(project.ResourceID(engine)))
		p01 = here.channels(ctx, &tanks, "p_01")[0]
		here.store(ctx, channel.Keys{p01}, 1, 2, 3)
	})
	// pathOf returns the path there of the copy of the channel here with key.
	pathOf := func(ctx context.Context, key channel.Key) string {
		GinkgoHelper()
		return path(ctx, other, MustSucceed(here.copyOf(ctx, other, key)))
	}
	// newHere makes a channel here that holds 1, so a copy looks again at the paths.
	newHere := func(ctx context.Context, name string) channel.Keys {
		GinkgoHelper()
		added := here.channels(ctx, nil, name)
		here.store(ctx, added, 1)
		return added
	}
	// statusIs waits until the status of the link with key warns with message, and its
	// description holds each of whys.
	statusIs := func(
		ctx context.Context,
		key link.Key,
		message string,
		whys ...string,
	) {
		GinkgoHelper()
		Eventually(here.statusOf).WithArguments(ctx, key).
			WithTimeout(10 * time.Second).
			Should(SatisfyAll(
				HaveField("Variant", status.VariantWarning),
				HaveField("Message", message),
				HaveField("Description", SatisfyAll(lo.Map(
					whys,
					func(why string, _ int) types.GomegaMatcher {
						return ContainSubstring(why)
					},
				)...)),
			))
	}

	Describe("PreviewProjects", func() {
		// preview returns what a rule for the whole Core does with each project.
		preview := func(
			ctx context.Context,
			projects ...replication.ProjectPair,
		) []replication.ProjectPreview {
			GinkgoHelper()
			return MustSucceed(
				here.runtime.PreviewProjects(ctx, draftOf(line), projects),
			)
		}
		// targetIs matches the preview of the project engine with the one channel p_01.
		targetIs := func(
			to any,
			taken types.GomegaMatcher,
		) types.GomegaMatcher {
			return ConsistOf(SatisfyAll(
				HaveField("Project", HaveValue(Equal(engine))),
				HaveField("Name", "Engine 1.2"),
				HaveField("Channels", BeEquivalentTo(1)),
				HaveField("To.Variant", to),
				taken,
			))
		}
		free := SatisfyAll(HaveField("Taken", BeZero()), HaveField("First", BeNil()))

		It("Should name a project that the copies make, and make nothing", func(
			ctx SpecContext,
		) {
			Expect(preview(ctx)).To(targetIs(
				replication.MadeProjectTarget{Name: "Engine 1.2"}, free,
			))
			var projects []project.Project
			Expect(other.Project.NewRetrieve().Entries(&projects).
				Exec(ctx, other.DB)).To(Succeed())
			Expect(projects).ToNot(ContainElement(HaveField("Name", "Engine 1.2")))
			Expect(here.copyOf(ctx, other, p01)).Error().
				To(MatchError(query.ErrNotFound))
		})

		It("Should name the project there with the same name", func(ctx SpecContext) {
			there := newProject(ctx, other, "Engine 1.2")
			Expect(preview(ctx)).To(targetIs(
				replication.ExistingProjectTarget{Key: there, Name: "Engine 1.2"}, free,
			))
		})

		It("Should count the channels whose path is taken", func(ctx SpecContext) {
			there := newProject(ctx, other, "Engine 1.2")
			in := newFolder(ctx, other, "Tanks", new(project.ResourceID(there)))
			newChannel(ctx, other, channel.Channel{Name: "p_01", Group: &in})
			Expect(preview(ctx)).To(targetIs(
				replication.ExistingProjectTarget{Key: there, Name: "Engine 1.2"},
				SatisfyAll(
					HaveField("Taken", BeEquivalentTo(1)),
					HaveField("First.Path", "Engine 1.2.Tanks.p_01"),
					HaveField("First.Reason", ContainSubstring(
						"A channel of Core B has this path.",
					)),
				),
			))
		})

		It("Should count no copy that is there already as taken", func(
			ctx SpecContext,
		) {
			here.apply(ctx, wholeCore(line))
			here.arrive(ctx, other, channel.Keys{p01}, 1, 2, 3)
			Expect(preview(ctx)).To(targetIs(
				BeAssignableToTypeOf(replication.ExistingProjectTarget{}), free,
			))
		})

		It("Should name a new pick, and leave the copies where they are", func(
			ctx SpecContext,
		) {
			here.apply(ctx, wholeCore(line))
			here.arrive(ctx, other, channel.Keys{p01}, 1, 2, 3)
			hall := newProject(ctx, other, "Hall")
			pick := replication.ProjectPair{Project: &engine, There: hall}
			Expect(preview(ctx, pick)).To(targetIs(
				Equal(replication.ExistingProjectTarget{Key: hall, Name: "Hall"}), free,
			))
			cfg := wholeCore(line)
			cfg.Projects = []replication.ProjectPair{pick}
			here.apply(ctx, cfg)
			added := here.channels(ctx, &tanks, "p_02")
			here.store(ctx, added, 4)
			here.arrive(ctx, other, added, 4)
			Expect(pathOf(ctx, added[0])).To(Equal("Hall.Tanks.p_02"))
			Expect(pathOf(ctx, p01)).To(Equal("Engine 1.2.Tanks.p_01"))
		})

		It("Should use picks that are not saved", func(ctx SpecContext) {
			there := newProject(ctx, other, "Hall")
			Expect(preview(
				ctx, replication.ProjectPair{Project: &engine, There: there},
			)).To(targetIs(
				replication.ExistingProjectTarget{Key: there, Name: "Hall"}, free,
			))
			Expect(MustSucceed(here.Replication.Destination(
				ctx, here.DB, line,
			)).Projects).To(BeEmpty())
		})

		It("Should say that a picked project is gone", func(ctx SpecContext) {
			Expect(preview(
				ctx, replication.ProjectPair{Project: &engine, There: uuid.New()},
			)).To(targetIs(
				replication.GoneProjectTarget{},
				HaveField("Taken", BeEquivalentTo(1)),
			))
		})

		It("Should put the Global tier first", func(ctx SpecContext) {
			here.channels(ctx, nil, "ambient")
			Expect(preview(ctx)).To(HaveExactElements(
				SatisfyAll(
					HaveField("Project", BeNil()),
					HaveField("Name", "Global"),
					HaveField("To.Variant", replication.GlobalProjectTarget{}),
				),
				HaveField("Name", "Engine 1.2"),
			))
		})

		It("Should refuse a project that is picked twice", func(ctx SpecContext) {
			pair := replication.ProjectPair{Project: &engine, There: uuid.New()}
			Expect(here.runtime.PreviewProjects(
				ctx, draftOf(line), []replication.ProjectPair{pair, pair},
			)).Error().To(MatchError(validate.ErrValidation))
		})

		It("Should refuse a rule that a save refuses", func(ctx SpecContext) {
			r := draftOf(line)
			r.Samples = reduced(0, telem.AggregationAverage)
			Expect(here.runtime.PreviewProjects(ctx, r, nil)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("samples.rate: ")),
			))
		})
	})

	It("Should copy samples to the paths that the channels have here", func(
		ctx SpecContext,
	) {
		keys := append(here.channels(ctx, nil, "ambient"), p01)
		here.store(ctx, keys[:1], 1, 2, 3)
		here.apply(ctx, wholeCore(line))
		here.arrive(ctx, other, keys, 1, 2, 3)
		here.store(ctx, keys, 10, 11)
		here.arrive(ctx, other, keys, 1, 2, 3, 10, 11)
		Expect(pathOf(ctx, keys[0])).To(Equal("ambient"))
		Expect(pathOf(ctx, p01)).To(Equal("Engine 1.2.Tanks.p_01"))
	})

	It("Should keep to the project of the same name once it has another one", func(
		ctx SpecContext,
	) {
		there := newProject(ctx, other, "Engine 1.2")
		folder := newFolder(ctx, other, "Tanks", new(project.ResourceID(there)))
		here.apply(ctx, wholeCore(line))
		here.arrive(ctx, other, channel.Keys{p01}, 1, 2, 3)
		Expect(here.copyOf(ctx, other, p01)).To(HaveField("Group", &folder))
		here.cut(line)
		Expect(other.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return other.Project.NewWriter(tx).Rename(ctx, there, "Engine 3")
		})).To(Succeed())
		added := here.channels(ctx, &tanks, "p_02")
		here.store(ctx, added, 5)
		here.reopen(ctx)
		here.restore(line)
		here.arrive(ctx, other, added, 5)
		Expect(pathOf(ctx, added[0])).To(Equal("Engine 3.Tanks.p_02"))
	})

	It("Should use the projects that a person picked", func(ctx SpecContext) {
		picked := newProject(ctx, other, "Engine 3")
		keys := append(here.channels(ctx, nil, "ambient"), p01)
		here.store(ctx, keys[:1], 1, 2, 3)
		cfg := wholeCore(line)
		cfg.Projects = []replication.ProjectPair{
			{There: picked}, {Project: &engine, There: picked},
		}
		here.apply(ctx, cfg)
		here.arrive(ctx, other, keys, 1, 2, 3)
		Expect(pathOf(ctx, keys[0])).To(Equal("Engine 3.ambient"))
		Expect(pathOf(ctx, p01)).To(Equal("Engine 3.Tanks.p_01"))
	})

	It("Should name Global when the project picked for it is gone", func(
		ctx SpecContext,
	) {
		here.channels(ctx, nil, "ambient")
		cfg := wholeCore(line)
		cfg.Projects = []replication.ProjectPair{{There: project.Key{7}}}
		here.apply(ctx, cfg)
		statusIs(
			ctx, line, "1 path is not free on Core B",
			"`Global` (1 channel)", "Pick another project",
		)
		here.arrive(ctx, other, channel.Keys{p01}, 1, 2, 3)
	})

	It("Should make a project again that was deleted there, once a person asks", func(
		ctx SpecContext,
	) {
		here.apply(ctx, wholeCore(line))
		here.arrive(ctx, other, channel.Keys{p01}, 1, 2, 3)
		here.cut(line)
		held := MustSucceed(here.copyOf(ctx, other, p01))
		deleteChannel(ctx, other, held.Key())
		Expect(other.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return other.Project.NewWriter(tx).Delete(ctx, *held.Project)
		})).To(Succeed())
		here.restore(line)
		Expect(here.runtime.CopyAgain(ctx, line)).To(Succeed())
		here.arrive(ctx, other, channel.Keys{p01}, 1, 2, 3)
		Expect(pathOf(ctx, p01)).To(Equal("Engine 1.2.Tanks.p_01"))
	})

	Describe("A path that is not free", func() {
		DescribeTable("Should stay as it is, while the other channels go on",
			func(
				ctx SpecContext,
				hold func(ctx context.Context, there project.Key) (free func()),
				taken, why string,
			) {
				free := hold(ctx, newProject(ctx, other, "Engine 1.2"))
				ambient := here.channels(ctx, nil, "ambient")
				here.store(ctx, ambient, 1, 2, 3)
				here.apply(ctx, wholeCore(line))
				here.arrive(ctx, other, ambient, 1, 2, 3)
				statusIs(
					ctx, line, "1 path is not free on Core B",
					"`"+taken+"` (1 channel)", why,
				)
				Expect(here.copyOf(ctx, other, p01)).Error().
					To(MatchError(query.ErrNotFound))

				By("Copying all its samples by itself once the path is free")
				free()
				here.arrive(ctx, other, channel.Keys{p01}, 1, 2, 3)
				Expect(pathOf(ctx, p01)).To(Equal("Engine 1.2.Tanks.p_01"))
			},
			Entry("with a channel of that Core",
				func(ctx context.Context, there project.Key) func() {
					in := newFolder(ctx, other, "Tanks", new(project.ResourceID(there)))
					key := newChannel(
						ctx, other, channel.Channel{Name: "p_01", Group: &in},
					)
					return func() { deleteChannel(ctx, other, key) }
				}, "Engine 1.2.Tanks.p_01", "A channel of Core B has this path."),
			Entry("with the copy of a channel of a third Core",
				func(ctx context.Context, there project.Key) func() {
					in := newFolder(ctx, other, "Tanks", new(project.ResourceID(there)))
					key := newChannel(ctx, other, channel.Channel{
						Name: "p_01", Group: &in, Origin: &channel.Origin{
							Core: project.Key{7}, Channel: 1,
						},
					})
					return func() { deleteChannel(ctx, other, key) }
				}, "Engine 1.2.Tanks.p_01", "a channel of another Core has this path"),
			Entry("with the copy of a channel that is gone here",
				func(ctx context.Context, there project.Key) func() {
					in := newFolder(ctx, other, "Tanks", new(project.ResourceID(there)))
					key := newChannel(ctx, other, channel.Channel{
						Name: "p_01", Group: &in, Origin: &channel.Origin{
							Core: here.ClusterKey, Channel: 1 << 19,
						},
					})
					return func() { deleteChannel(ctx, other, key) }
				}, "Engine 1.2.Tanks.p_01", "this Core no longer has"),
			Entry("with a folder of its name",
				func(ctx context.Context, there project.Key) func() {
					in := newFolder(ctx, other, "Tanks", new(project.ResourceID(there)))
					key := newFolder(ctx, other, "p_01", new(group.ResourceID(in)))
					return func() { deleteFolder(ctx, other, key) }
				}, "Engine 1.2.Tanks.p_01", "A folder has this path."),
			Entry("with a channel where its folder must be",
				func(ctx context.Context, there project.Key) func() {
					key := newChannel(
						ctx, other, channel.Channel{Name: "Tanks", Project: &there},
					)
					return func() { deleteChannel(ctx, other, key) }
				}, "Engine 1.2.Tanks", "A channel of Core B has this path."),
			Entry("with the name of its folder at the top of Global",
				func(ctx context.Context, _ project.Key) func() {
					key := newFolder(ctx, other, "Tanks", nil)
					return func() { deleteFolder(ctx, other, key) }
				}, "Engine 1.2.Tanks",
				"Global has this name at its top, so no project can use it."),
		)

		It("Should copy the channel once its folder here has a free name", func(
			ctx SpecContext,
		) {
			newFolder(ctx, other, "Tanks", nil)
			here.apply(ctx, wholeCore(line))
			statusIs(ctx, line, "1 path is not free on Core B", "Global has this name")
			Expect(here.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return here.Group.NewWriter(tx).Rename(ctx, tanks, "Valves")
			})).To(Succeed())
			here.arrive(ctx, other, channel.Keys{p01}, 1, 2, 3)
			Expect(pathOf(ctx, p01)).To(Equal("Engine 1.2.Valves.p_01"))
		})

		It("Should be one entry for every channel under it", func(ctx SpecContext) {
			newChannel(ctx, other, channel.Channel{
				Name: "Tanks", Project: new(newProject(ctx, other, "Engine 1.2")),
			})
			here.channels(ctx, &tanks, "p_02", "p_03")
			here.apply(ctx, wholeCore(line))
			statusIs(ctx, line, "1 path is not free on Core B", "(3 channels)")
		})

		It("Should name the project that has a Global name at its top", func(
			ctx SpecContext,
		) {
			newChannel(ctx, other, channel.Channel{
				Name: "ambient", Project: new(newProject(ctx, other, "Engine 3")),
			})
			here.channels(ctx, nil, "ambient")
			here.apply(ctx, wholeCore(line))
			statusIs(
				ctx, line, "1 path is not free on Core B", "`ambient`",
				"The project Engine 3 has this name at its top, so Global cannot "+
					"use it.",
			)
		})

		It("Should leave each of two swapped channels its name there", func(
			ctx SpecContext,
		) {
			keys := here.channels(ctx, nil, "p_01", "p_02")
			here.store(ctx, keys, 1)
			here.apply(ctx, wholeCore(line))
			here.arrive(ctx, other, keys, 1)
			here.cut(line)
			for i, name := range []string{"p_03", "p_01", "p_02"} {
				here.rename(ctx, keys[i%2], name)
			}
			here.restore(line)
			here.store(ctx, keys, 5)
			here.arrive(ctx, other, keys, 1, 5)
			Expect(pathOf(ctx, keys[0])).To(Equal("p_01"))
			Expect(pathOf(ctx, keys[1])).To(Equal("p_02"))
			statusIs(
				ctx, line, "2 paths are not free on Core B",
				"1 more path cannot be used.",
				"Until then the copy has the name p_0",
			)
		})

		It("Should give a copy the name that another rename frees", func(
			ctx SpecContext,
		) {
			keys := here.channels(ctx, nil, "p_01", "p_02", "p_03")
			here.store(ctx, keys, 1)
			here.apply(ctx, wholeCore(line))
			here.arrive(ctx, other, keys, 1)
			here.cut(line)
			// The first channel in the list needs the name that the last one frees.
			for i, name := range []string{"p_04", "p_03", "p_02"} {
				here.rename(ctx, keys[2-i], name)
			}
			here.restore(line)
			here.store(ctx, keys, 5)
			here.arrive(ctx, other, keys, 1, 5)
			// The samples and the names cross on their own, in any order.
			for i, name := range []string{"p_02", "p_03", "p_04"} {
				Eventually(pathOf).WithArguments(ctx, keys[i]).
					WithTimeout(10 * time.Second).
					Should(Equal(name))
			}
		})
	})

	It("Should not make a project again that a person deleted there", func(
		ctx SpecContext,
	) {
		here.apply(ctx, wholeCore(line))
		here.arrive(ctx, other, channel.Keys{p01}, 1, 2, 3)
		here.cut(line)
		held := MustSucceed(here.copyOf(ctx, other, p01))
		deleteChannel(ctx, other, held.Key())
		Expect(other.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return other.Project.NewWriter(tx).Delete(ctx, *held.Project)
		})).To(Succeed())
		added := append(
			here.channels(ctx, &tanks, "p_02"), here.channels(ctx, nil, "ambient")...,
		)
		here.store(ctx, added, 5)
		here.reopen(ctx)
		here.restore(line)
		here.arrive(ctx, other, added[1:], 5)
		statusIs(ctx, line, "1 path is not free on Core B", "Pick another project")
		Expect(other.Project.NewRetrieve().
			Where(project.MatchNames("Engine 1.2")).
			Exists(ctx, other.DB)).To(BeFalse())
	})

	It("Should go on without what the user of the link cannot create", func(
		ctx SpecContext,
	) {
		as := other.CreateUser(ctx)
		grant := func(typ resource.Type, actions ...access.Action) {
			GinkgoHelper()
			MustSucceed(rbactestutil.Grant(
				ctx, other.DB, other.RBAC, other.User, as, actions,
				resource.ID{Type: typ},
			))
		}
		grant(resource.TypeProject, access.ActionRetrieve)
		grant(resource.TypeGroup, access.ActionRetrieve, access.ActionCreate)
		grant(resource.TypeChannel, access.AllActions...)
		grant(resource.TypeFramer, access.AllActions...)
		p02 := here.channels(ctx, &tanks, "p_02")[0]
		here.store(ctx, channel.Keys{p02}, 4)
		ambient := here.channels(ctx, nil, "ambient")
		here.store(ctx, ambient, 5)
		weak := here.LinkAs(ctx, other, "Weak", as)
		here.apply(ctx, wholeCore(weak))
		here.arrive(ctx, other, ambient, 5)
		statusIs(ctx, weak, "1 path is not free on Weak", "Weak refused it")

		By("Leaving out a folder in a project that it cannot update")
		newProject(ctx, other, "Engine 3")
		Expect(here.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return here.Project.NewWriter(tx).Rename(ctx, engine, "Engine 3")
		})).To(Succeed())
		statusIs(ctx, weak, "1 path is not free on Weak", "Engine 3.Tanks")
		here.store(ctx, ambient, 6)
		here.arrive(ctx, other, ambient, 5, 6)

		By("Leaving out the channels of a folder that it cannot update")
		grant(resource.TypeProject, access.ActionUpdate)
		here.arrive(ctx, other, newHere(ctx, "ambient_2"), 1)
		statusIs(ctx, weak, "2 paths are not free on Weak", "Engine 3.Tanks.p_0")

		By("Copying each channel once it has every right")
		grant(resource.TypeGroup, access.ActionUpdate)
		here.arrive(ctx, other, newHere(ctx, "ambient_3"), 1)
		here.arrive(ctx, other, channel.Keys{p01}, 1, 2, 3)
		here.arrive(ctx, other, channel.Keys{p02}, 4)
		Expect(pathOf(ctx, p01)).To(Equal("Engine 3.Tanks.p_01"))
	})

	It("Should go on with copies that the user of the link cannot change", func(
		ctx SpecContext,
	) {
		as := other.CreateUser(ctx)
		for typ, actions := range map[resource.Type][]access.Action{
			resource.TypeProject: access.AllActions,
			resource.TypeGroup:   access.AllActions,
			resource.TypeFramer:  access.AllActions,
			resource.TypeChannel: {access.ActionCreate, access.ActionRetrieve},
		} {
			MustSucceed(rbactestutil.Grant(
				ctx, other.DB, other.RBAC, other.User, as, actions,
				resource.ID{Type: typ},
			))
		}
		keys := append(here.channels(ctx, nil, "ambient"), p01)
		here.store(ctx, keys[:1], 1, 2, 3)
		weak := here.LinkAs(ctx, other, "Weak", as)
		here.apply(ctx, wholeCore(weak))
		here.arrive(ctx, other, keys, 1, 2, 3)
		Expect(here.DB.WithTx(ctx, func(tx gorp.Tx) error {
			w := here.Channel.NewWriter(tx)
			if err := w.Rename(ctx, keys[0], "ambient_2", false); err != nil {
				return err
			}
			_, err := w.Apply(ctx, p01, channel.NewSetAction(channel.SetPayload{
				Path: []string{"description"}, Value: "Fuel",
			}))
			return err
		})).To(Succeed())
		statusIs(ctx, weak, "2 paths are not free on Weak", "Weak refused it")
		here.store(ctx, keys, 10)
		here.arrive(ctx, other, keys, 1, 2, 3, 10)
		Expect(pathOf(ctx, keys[0])).To(Equal("ambient"))
	})

	It("Should copy as many channels as the license there allows", func(
		ctx SpecContext,
	) {
		small := testutil.ServeLimited(ctx, "Small", 20)
		names := lo.Times(20, func(i int) string { return "t_" + string(rune('a'+i)) })
		here.store(ctx, here.channels(ctx, nil, names...), 1)
		toSmall := here.linkTo(ctx, small, "Small")
		here.apply(ctx, wholeCore(toSmall))
		var left int
		Eventually(func(g Gomega) {
			var copies []channel.Channel
			g.Expect(small.Channel.NewRetrieve().
				Where(channel.MatchOriginCore(here.ClusterKey)).
				Entries(&copies).
				Exec(ctx, small.DB)).To(Succeed())
			g.Expect(copies).ToNot(BeEmpty())
			for _, ch := range copies {
				g.Expect(small.Held(ctx, ch.Key())).ToNot(BeEmpty())
			}
			left = 21 - len(copies)
		}).WithTimeout(20 * time.Second).Should(Succeed())
		Expect(left).To(BeNumerically(">", 1))
		Expect(small.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return small.Channel.NewWriter(tx).Create(
				ctx, &channel.Channel{Name: "one more", DataType: telem.Int64T},
			)
		})).To(MatchError(license.ErrTooMany))
		statusIs(
			ctx, toSmall, fmt.Sprintf("%d channels not copied", left),
			"The license of Small allows no more channels.",
		)
	})

	It(
		"Should leave the metrics out of a policy for the whole Core",
		func(ctx SpecContext) {
			here.apply(ctx, wholeCore(line))
			here.arrive(ctx, other, channel.Keys{p01}, 1, 2, 3)
			var copies []channel.Channel
			Expect(other.Channel.NewRetrieve().
				Where(channel.MatchOriginCore(here.ClusterKey)).
				Entries(&copies).
				Exec(ctx, other.DB)).To(Succeed())
			Expect(copies).To(HaveExactElements(HaveField("Name", "p_01")))
		},
	)

	It("Should give two Cores one project, with one of them for each channel", func(
		ctx SpecContext,
	) {
		twin := serveSender(ctx, "Core A")
		back := twin.linkTo(ctx, other, "Core B")
		in := newFolder(ctx, twin.Core, "Tanks", new(project.ResourceID(
			newProject(ctx, twin.Core, "Engine 1.2"),
		)))
		theirs := twin.channels(ctx, &in, "p_01", "p_02")
		twin.store(ctx, theirs, 7)
		here.apply(ctx, wholeCore(line))
		here.arrive(ctx, other, channel.Keys{p01}, 1, 2, 3)
		twin.apply(ctx, wholeCore(back))
		twin.arrive(ctx, other, theirs[1:], 7)
		Expect(twin.copyOf(ctx, other, theirs[0])).Error().
			To(MatchError(query.ErrNotFound))
		here.arrive(ctx, other, channel.Keys{p01}, 1, 2, 3)
		first := MustSucceed(here.copyOf(ctx, other, p01))
		second := MustSucceed(twin.copyOf(ctx, other, theirs[1]))
		Expect(second.Group).To(Equal(first.Group))
		Expect(other.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return other.LinePlot.NewWriter(tx).Create(ctx, new(defaults.Fill(
				lineplot.LinePlot{
					Project: first.Project,
					Name:    "Both",
					Channels: lineplot.Channels{
						Y1: channel.Keys{first.Key(), second.Key()},
					},
				},
			)))
		})).To(Succeed())
	})
})

// deleteChannel deletes the channel of c with key, also when the writer of a copy,
// whose link was just cut, still ends.
func deleteChannel(ctx context.Context, c testutil.Core, key channel.Key) {
	GinkgoHelper()
	Eventually(func() error {
		return c.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return c.Channel.NewWriter(tx).Delete(ctx, key, false)
		})
	}).WithTimeout(10 * time.Second).Should(Succeed())
}

func deleteFolder(ctx context.Context, c testutil.Core, key group.Key) {
	GinkgoHelper()
	Expect(c.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return c.Group.NewWriter(tx).Delete(ctx, key)
	})).To(Succeed())
}
