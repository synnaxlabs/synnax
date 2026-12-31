// Copyright 2026 Synnax Labs, Inc.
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
	"strings"
	"time"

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
	linkcopy "github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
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

// invalid matches a validation error whose message holds why.
func invalid(why string) types.GomegaMatcher {
	return SatisfyAll(
		MatchError(validate.ErrValidation), MatchError(ContainSubstring(why)),
	)
}

var _ = Describe("Plan", func() {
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
		line = here.LinkTo(ctx, other, "Core B")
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
	// newHere makes a channel here that holds 1, so a task looks again at the paths.
	newHere := func(ctx context.Context, name string) channel.Keys {
		GinkgoHelper()
		added := here.channels(ctx, nil, name)
		here.store(ctx, added, 1)
		return added
	}
	statusIs := func(ctx context.Context, t task.Task, message, why string) {
		GinkgoHelper()
		Eventually(here.statusOf).WithArguments(ctx, t).
			WithTimeout(10 * time.Second).
			Should(SatisfyAll(
				HaveField("Variant", status.VariantWarning),
				HaveField("Message", message),
				HaveField("Description", ContainSubstring(why)),
			))
	}

	It("Should copy samples to the paths that the channels have here", func(
		ctx SpecContext,
	) {
		keys := append(here.channels(ctx, nil, "ambient"), p01)
		here.store(ctx, keys[:1], 1, 2, 3)
		cfg := wholeCore(line)
		global := linkcopy.PlannedProject{Name: "Global"}
		Expect(here.factory.Plan(ctx, cfg)).To(Equal(linkcopy.Plan{
			Projects: []linkcopy.PlannedProject{
				{Project: &engine, Name: "Engine 1.2"}, global,
			},
		}))
		Expect(other.Project.NewRetrieve().
			Where(project.MatchNames("Engine 1.2")).
			Exists(ctx, other.DB)).To(BeFalse())
		DeferCleanup(here.start(ctx, here.newTask(ctx, "Copy", cfg)))
		here.arrive(ctx, other, keys, 1, 2, 3)
		here.store(ctx, keys, 10, 11)
		here.arrive(ctx, other, keys, 1, 2, 3, 10, 11)
		Expect(pathOf(ctx, keys[0])).To(Equal("ambient"))
		Expect(pathOf(ctx, p01)).To(Equal("Engine 1.2.Tanks.p_01"))
		made := MustSucceed(here.copyOf(ctx, other, p01)).Project
		Expect(here.factory.Plan(ctx, cfg)).To(Equal(linkcopy.Plan{
			Projects: []linkcopy.PlannedProject{
				{Project: &engine, There: made, Name: "Engine 1.2"}, global,
			},
		}))
	})

	It("Should keep to the project of the same name once it has another one", func(
		ctx SpecContext,
	) {
		there := newProject(ctx, other, "Engine 1.2")
		folder := newFolder(ctx, other, "Tanks", new(project.ResourceID(there)))
		t := here.newTask(ctx, "Copy", wholeCore(line))
		stop := here.start(ctx, t)
		here.arrive(ctx, other, channel.Keys{p01}, 1, 2, 3)
		Expect(here.copyOf(ctx, other, p01)).To(HaveField("Group", &folder))
		stop()
		Expect(other.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return other.Project.NewWriter(tx).Rename(ctx, there, "Engine 3")
		})).To(Succeed())
		added := here.channels(ctx, &tanks, "p_02")
		here.store(ctx, added, 5)
		here.reopen(ctx)
		DeferCleanup(here.start(ctx, t))
		here.arrive(ctx, other, added, 5)
		Expect(pathOf(ctx, added[0])).To(Equal("Engine 3.Tanks.p_02"))
	})

	It("Should use the projects that a person picked", func(ctx SpecContext) {
		picked := newProject(ctx, other, "Engine 3")
		keys := append(here.channels(ctx, nil, "ambient"), p01)
		here.store(ctx, keys[:1], 1, 2, 3)
		cfg := wholeCore(line)
		cfg.Projects = []linkcopy.ProjectPair{
			{There: picked}, {Project: &engine, There: picked},
		}
		Expect(here.factory.Plan(ctx, cfg)).To(HaveField("Projects", ConsistOf(
			linkcopy.PlannedProject{There: &picked, Name: "Engine 3"},
			linkcopy.PlannedProject{Project: &engine, There: &picked, Name: "Engine 3"},
		)))
		DeferCleanup(here.start(ctx, here.newTask(ctx, "Copy", cfg)))
		here.arrive(ctx, other, keys, 1, 2, 3)
		Expect(pathOf(ctx, keys[0])).To(Equal("Engine 3.ambient"))
		Expect(pathOf(ctx, p01)).To(Equal("Engine 3.Tanks.p_01"))
	})

	It("Should name Global when the project picked for it is gone", func(
		ctx SpecContext,
	) {
		keys := here.channels(ctx, nil, "ambient")
		cfg := wholeCore(line)
		cfg.Projects = []linkcopy.ProjectPair{{There: project.Key{7}}}
		Expect(here.factory.Plan(ctx, cfg)).To(HaveField("Taken", ConsistOf(SatisfyAll(
			HaveField("Path", "Global"),
			HaveField("Channels", HaveExactElements(keys[0])),
			HaveField("Reason", ContainSubstring("Pick another project")),
		))))
	})

	It("Should keep a picked project that is gone in the plan", func(
		ctx SpecContext,
	) {
		here.channels(ctx, nil, "ambient")
		cfg := wholeCore(line)
		cfg.Projects = []linkcopy.ProjectPair{
			{There: project.Key{7}}, {Project: &engine, There: project.Key{8}},
		}
		Expect(here.factory.Plan(ctx, cfg)).To(HaveField("Projects", ConsistOf(
			linkcopy.PlannedProject{There: &project.Key{7}, Name: "Global"},
			linkcopy.PlannedProject{
				Project: &engine, There: &project.Key{8}, Name: "Engine 1.2",
			},
		)))
	})

	It("Should plan from nothing once a person deleted the task", func(
		ctx SpecContext,
	) {
		cfg := wholeCore(line)
		first := MustSucceed(here.factory.Plan(ctx, cfg))
		t := here.newTask(ctx, "Copy", cfg)
		stop := here.start(ctx, t)
		here.arrive(ctx, other, channel.Keys{p01}, 1, 2, 3)
		stop()
		held := MustSucceed(here.copyOf(ctx, other, p01))
		deleteChannel(ctx, other, held.Key())
		Expect(other.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return other.Project.NewWriter(tx).Delete(ctx, *held.Project)
		})).To(Succeed())
		Expect(here.factory.Plan(ctx, cfg)).ToNot(Equal(first))
		here.deleteTask(ctx, t)
		Eventually(here.factory.Plan).WithArguments(ctx, cfg).
			WithTimeout(10 * time.Second).
			Should(Equal(first))
		DeferCleanup(here.start(ctx, here.newTask(ctx, "Copy", cfg)))
		here.arrive(ctx, other, channel.Keys{p01}, 1, 2, 3)
		Expect(pathOf(ctx, p01)).To(Equal("Engine 1.2.Tanks.p_01"))
	})

	It("Should plan the copies that a Core lost when it was rebuilt", func(
		ctx SpecContext,
	) {
		through, proxy := here.LinkThrough(ctx, other, "Lab")
		backup := other.Backup(ctx)
		cfg := wholeCore(through)
		first := MustSucceed(here.factory.Plan(ctx, cfg))
		t := here.newTask(ctx, "Copy", cfg)
		stop := here.start(ctx, t)
		here.arrive(ctx, other, channel.Keys{p01}, 1, 2, 3)
		stop()
		Expect(here.factory.Plan(ctx, cfg)).ToNot(Equal(first))
		proxy.Cut()
		other = testutil.ServeRebuilt(ctx, "Lab", backup)
		proxy.LeadTo(other)
		proxy.Restore()
		Eventually(here.factory.Plan).WithArguments(ctx, cfg).
			WithTimeout(20 * time.Second).
			Should(Equal(first))
		DeferCleanup(here.start(ctx, t))
		here.arrive(ctx, other, channel.Keys{p01}, 1, 2, 3)
		Expect(pathOf(ctx, p01)).To(Equal("Engine 1.2.Tanks.p_01"))
	})

	It("Should refuse a second pair of one project", func(ctx SpecContext) {
		cfg := wholeCore(line)
		cfg.Projects = []linkcopy.ProjectPair{
			{There: engine}, {Project: &engine, There: engine}, {There: engine},
		}
		Expect(here.LinkCopy.Config.Prepare(
			ctx, here.DB, task.Key{1}, "Copy", encode(cfg),
		)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"projects.2.project: must not be in the list twice",
			)),
		))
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
				cfg := wholeCore(line)
				Expect(here.factory.Plan(ctx, cfg)).To(HaveField(
					"Taken", ConsistOf(SatisfyAll(
						HaveField("Path", taken),
						HaveField("Channels", ConsistOf(p01)),
						HaveField("Reason", ContainSubstring(why)),
					)),
				))
				t := here.newTask(ctx, "Copy", cfg)
				stop := here.start(ctx, t)
				here.arrive(ctx, other, ambient, 1, 2, 3)
				statusIs(ctx, t, "1 path is not free on Core B", why)
				Expect(here.copyOf(ctx, other, p01)).Error().
					To(MatchError(query.ErrNotFound))
				stop()

				By("Copying all its samples once the path is free")
				free()
				DeferCleanup(here.start(ctx, t))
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
			t := here.newTask(ctx, "Copy", wholeCore(line))
			DeferCleanup(here.start(ctx, t))
			statusIs(ctx, t, "1 path is not free on Core B", "Global has this name")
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
			keys := append(here.channels(ctx, &tanks, "p_02", "p_03"), p01)
			Expect(here.factory.Plan(ctx, wholeCore(line))).To(HaveField(
				"Taken", ConsistOf(HaveField("Channels", ConsistOf(keys))),
			))
		})

		It("Should name the project that has a Global name at its top", func(
			ctx SpecContext,
		) {
			newChannel(ctx, other, channel.Channel{
				Name: "ambient", Project: new(newProject(ctx, other, "Engine 3")),
			})
			here.channels(ctx, nil, "ambient")
			Expect(here.factory.Plan(ctx, wholeCore(line))).To(HaveField(
				"Taken", ConsistOf(SatisfyAll(
					HaveField("Path", "ambient"),
					HaveField("Reason", ContainSubstring(
						"The project Engine 3 has this name at its top, so Global "+
							"cannot use it.",
					)),
				)),
			))
		})

		It("Should leave each of two swapped channels its name there", func(
			ctx SpecContext,
		) {
			keys := here.channels(ctx, nil, "p_01", "p_02")
			here.store(ctx, keys, 1)
			t := here.newTask(ctx, "Copy", wholeCore(line))
			stop := here.start(ctx, t)
			here.arrive(ctx, other, keys, 1)
			stop()
			for i, name := range []string{"p_03", "p_01", "p_02"} {
				here.rename(ctx, keys[i%2], name)
			}
			DeferCleanup(here.start(ctx, t))
			here.store(ctx, keys, 5)
			here.arrive(ctx, other, keys, 1, 5)
			Expect(pathOf(ctx, keys[0])).To(Equal("p_01"))
			Expect(pathOf(ctx, keys[1])).To(Equal("p_02"))
			statusIs(ctx, t, "2 paths are not free on Core B",
				"1 more path is in the settings of the task.")
			statusIs(ctx, t, "2 paths are not free on Core B",
				"Until then the copy has the name p_0")
		})

		It("Should give a copy the name that another rename frees", func(
			ctx SpecContext,
		) {
			keys := here.channels(ctx, nil, "p_01", "p_02", "p_03")
			here.store(ctx, keys, 1)
			t := here.newTask(ctx, "Copy", wholeCore(line))
			stop := here.start(ctx, t)
			here.arrive(ctx, other, keys, 1)
			stop()
			// The first channel in the list needs the name that the last one frees.
			for i, name := range []string{"p_04", "p_03", "p_02"} {
				here.rename(ctx, keys[2-i], name)
			}
			Expect(here.factory.Plan(ctx, wholeCore(line))).
				To(HaveField("Taken", BeEmpty()))
			DeferCleanup(here.start(ctx, t))
			here.store(ctx, keys, 5)
			here.arrive(ctx, other, keys, 1, 5)
			for i, name := range []string{"p_02", "p_03", "p_04"} {
				Expect(pathOf(ctx, keys[i])).To(Equal(name))
			}
		})
	})

	It("Should not make a project again that a person deleted there", func(
		ctx SpecContext,
	) {
		t := here.newTask(ctx, "Copy", wholeCore(line))
		stop := here.start(ctx, t)
		here.arrive(ctx, other, channel.Keys{p01}, 1, 2, 3)
		stop()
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
		Expect(here.factory.Plan(ctx, wholeCore(line))).To(HaveField(
			"Projects", ContainElement(linkcopy.PlannedProject{
				Project: &engine, There: held.Project, Name: "Engine 1.2",
			}),
		))
		DeferCleanup(here.start(ctx, t))
		here.arrive(ctx, other, added[1:], 5)
		statusIs(ctx, t, "1 path is not free on Core B", "Pick another project")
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
		t := here.newTask(ctx, "Copy", wholeCore(here.LinkAs(ctx, other, "Weak", as)))
		DeferCleanup(here.start(ctx, t))
		here.arrive(ctx, other, ambient, 5)
		statusIs(ctx, t, "1 path is not free on Weak", "Weak refused it")

		By("Leaving out a folder in a project that it cannot update")
		newProject(ctx, other, "Engine 3")
		Expect(here.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return here.Project.NewWriter(tx).Rename(ctx, engine, "Engine 3")
		})).To(Succeed())
		statusIs(ctx, t, "1 path is not free on Weak", "Engine 3.Tanks")
		here.store(ctx, ambient, 6)
		here.arrive(ctx, other, ambient, 5, 6)

		By("Leaving out the channels of a folder that it cannot update")
		grant(resource.TypeProject, access.ActionUpdate)
		here.arrive(ctx, other, newHere(ctx, "ambient_2"), 1)
		statusIs(ctx, t, "2 paths are not free on Weak", "Engine 3.Tanks.p_0")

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
		t := here.newTask(ctx, "Copy", wholeCore(here.LinkAs(ctx, other, "Weak", as)))
		DeferCleanup(here.start(ctx, t))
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
		statusIs(ctx, t, "2 paths are not free on Weak", "Weak refused it")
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
		t := here.newTask(ctx, "Copy", wholeCore(here.LinkTo(ctx, small, "Small")))
		DeferCleanup(here.start(ctx, t))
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
			ctx, t, fmt.Sprintf("%d channels not copied to Small", left),
			"The license of Small allows no more channels.",
		)
	})

	It("Should leave the metrics out of a wide source", func(ctx SpecContext) {
		DeferCleanup(here.start(ctx, here.newTask(ctx, "Copy", wholeCore(line))))
		here.arrive(ctx, other, channel.Keys{p01}, 1, 2, 3)
		var copies []channel.Channel
		Expect(other.Channel.NewRetrieve().
			Where(channel.MatchOriginCore(here.ClusterKey)).
			Entries(&copies).
			Exec(ctx, other.DB)).To(Succeed())
		Expect(copies).To(HaveExactElements(HaveField("Name", "p_01")))
	})

	It("Should leave out a metric that a user moved out of its folder", func(
		ctx SpecContext,
	) {
		var metrics []channel.Channel
		Expect(here.Channel.NewRetrieve().
			Where(channel.MatchGroups(here.Metrics.Folder())).
			Entries(&metrics).
			Exec(ctx, here.DB)).To(Succeed())
		// A calculation reads the two sizes, so they cannot move into a project.
		moved := MustBeOK(lo.Find(metrics, func(ch channel.Channel) bool {
			return strings.HasSuffix(ch.Name, "_cpu_percentage")
		}))
		move := func(ctx context.Context, to *group.Key) {
			GinkgoHelper()
			Expect(here.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return here.Channel.NewWriter(tx).SetGroup(ctx, to, moved.Key())
			})).To(Succeed())
		}
		DeferCleanup(move, moved.Group)
		move(ctx, &tanks)
		DeferCleanup(here.start(ctx, here.newTask(ctx, "Copy", wholeCore(line))))
		here.arrive(ctx, other, channel.Keys{p01}, 1, 2, 3)
		Expect(here.copyOf(ctx, other, moved.Key())).Error().
			To(MatchError(query.ErrNotFound))
		cfg := wholeCore(line)
		cfg.Sources = append(cfg.Sources, linkcopy.Source{
			Item: item(moved.Key()), Every: 1, Aggregation: telem.AggregationDecimate,
		})
		Expect(here.factory.Plan(ctx, cfg)).Error().
			To(invalid(moved.Name + " is a metric of this Core"))
	})

	It("Should refuse a source of the metrics, folder and channel", func(
		ctx SpecContext,
	) {
		refuses := func(source linkcopy.Source, why string) {
			GinkgoHelper()
			cfg := wholeCore(line)
			cfg.Sources = append(cfg.Sources, source)
			Expect(here.factory.Plan(ctx, cfg)).Error().To(invalid(why))
		}
		var metrics []channel.Channel
		Expect(here.Channel.NewRetrieve().
			Where(channel.MatchGroups(here.Metrics.Folder())).
			Entries(&metrics).
			Exec(ctx, here.DB)).To(Succeed())
		Expect(metrics).ToNot(BeEmpty())
		refuses(
			linkcopy.Source{
				Item:        item(metrics[0].Key()),
				Every:       1,
				Aggregation: telem.AggregationDecimate,
			},
			metrics[0].Name+" is a metric of this Core, and metrics stay on their Core.",
		)
		folder := &linkcopy.Item{
			Variant: linkcopy.GroupItem{Group: here.Metrics.Folder()},
		}
		refuses(
			linkcopy.Source{
				Item:        folder,
				Every:       1,
				Aggregation: telem.AggregationDecimate,
			},
			"The metrics of this Core stay on this Core.",
		)
		By("Taking a source that leaves them out")
		cfg := wholeCore(line)
		cfg.Sources = append(cfg.Sources, linkcopy.Source{
			Item:        folder,
			Every:       1,
			Aggregation: telem.AggregationDecimate,
			Excluded:    true,
		})
		Expect(here.factory.Plan(ctx, cfg)).To(HaveField("Taken", BeEmpty()))
	})

	It("Should take parts of any project, whatever the project of the task", func(
		ctx SpecContext,
	) {
		cfg := wholeCore(line)
		cfg.Sources = append(cfg.Sources, linkcopy.Source{
			Item:  &linkcopy.Item{Variant: linkcopy.GroupItem{Group: tanks}},
			Every: 1, Excluded: true, Aggregation: telem.AggregationDecimate,
		}, linkcopy.Source{
			Item: item(p01), Every: 10, Aggregation: telem.AggregationAverage,
		})
		t := task.Task{
			Name:   "Copy",
			Type:   "link_copy",
			Rack:   new(here.Rack.EmbeddedKey),
			Config: encode(cfg),
		}
		Expect(here.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return here.Task.NewWriter(tx).Create(ctx, &t)
		})).To(Succeed())
	})

	It("Should give two Cores one project, with one source for each channel", func(
		ctx SpecContext,
	) {
		twin := serveSender(ctx, "Core A")
		back := twin.LinkTo(ctx, other, "Core B")
		in := newFolder(ctx, twin.Core, "Tanks", new(project.ResourceID(
			newProject(ctx, twin.Core, "Engine 1.2"),
		)))
		theirs := twin.channels(ctx, &in, "p_01", "p_02")
		twin.store(ctx, theirs, 7)
		DeferCleanup(here.start(ctx, here.newTask(ctx, "Copy", wholeCore(line))))
		here.arrive(ctx, other, channel.Keys{p01}, 1, 2, 3)
		DeferCleanup(twin.start(ctx, twin.newTask(ctx, "Copy", wholeCore(back))))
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

	DescribeTable("Should refuse", func(
		ctx SpecContext,
		cfg func(ctx context.Context) linkcopy.Config,
		refusal types.GomegaMatcher,
	) {
		Expect(here.factory.Plan(ctx, cfg(ctx))).Error().To(refusal)
	},
		Entry("a link that does not exist", func(context.Context) linkcopy.Config {
			return wholeCore(link.Key{9})
		}, MatchError(query.ErrNotFound)),
		Entry("a link that is down", func(ctx context.Context) linkcopy.Config {
			return wholeCore(here.LinkDown(ctx, "Core C"))
		}, MatchError(link.ErrDown)),
		Entry("a link back to this Core", func(ctx context.Context) linkcopy.Config {
			return wholeCore(here.LinkTo(ctx, here.Core, "Core A"))
		}, invalid("The link leads back to this Core")),
		Entry("a config with no sources", func(context.Context) linkcopy.Config {
			return linkcopy.Config{Link: line}
		}, invalid("The task names no channels")),
		Entry("a config that is not valid", func(context.Context) linkcopy.Config {
			return linkcopy.Config{Link: line, Sources: []linkcopy.Source{{}}}
		}, invalid("every")),
	)

	It("Should give a client the reason of a refusal as a validation error", func(
		ctx SpecContext,
	) {
		self := here.LinkTo(ctx, here.Core, "Core A")
		session := MustSucceed(here.Link.Session(ctx, self))
		DeferCleanup(session.Close)
		type request struct {
			Config linkcopy.Config `json:"config"`
		}
		Expect(session.Send[request, linkcopy.Plan](
			ctx, "/api/v1/link/copy/plan", request{Config: wholeCore(self)},
		)).Error().To(invalid("The link leads back to this Core"))
	})
})

func deleteChannel(ctx context.Context, c testutil.Core, key channel.Key) {
	GinkgoHelper()
	Expect(c.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return c.Channel.NewWriter(tx).Delete(ctx, key, false)
	})).To(Succeed())
}

func deleteFolder(ctx context.Context, c testutil.Core, key group.Key) {
	GinkgoHelper()
	Expect(c.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return c.Group.NewWriter(tx).Delete(ctx, key)
	})).To(Succeed())
}
