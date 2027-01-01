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
	"strings"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Handles", Ordered, ContinueOnFailure, func() {
	var (
		x      fixture
		folder *group.Key
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		x = openFixture(ctx)
		folder = x.folder(ctx, UniqueChannelName(), nil)
	})
	// place returns folder, or nil for the top level.
	place := func(inFolder bool) *group.Key {
		if inFolder {
			return folder
		}
		return nil
	}
	createAgain := func(ctx SpecContext, name string, g *group.Key) channel.Channel {
		GinkgoHelper()
		ch := virtualIn(name, g)
		Expect(x.create(ctx, &ch, channel.RetrieveIfExists())).To(Succeed())
		return ch
	}
	applyRename := func(ctx SpecContext, k channel.Key, name string) error {
		return x.apply(
			ctx,
			k,
			channel.NewSetAction(
				channel.SetPayload{Path: []string{"handle"}, Value: name},
			),
		)
	}
	taken := func(name string) OmegaMatcher {
		return MatchError(ContainSubstring(
			takenText("channel", name, nil),
		))
	}

	Describe("Create", func() {
		It("Should give channels in two folders one name", func(ctx SpecContext) {
			name := UniqueChannelName()
			Expect(x.createMany(ctx, virtualIn(name, folder), virtualIn(name, nil))).
				To(Succeed())
			var stored []channel.Channel
			Expect(x.svc.NewRetrieve().
				Where(channel.MatchHandles(name)).
				Entries(&stored).
				Exec(ctx, x.db)).To(Succeed())
			Expect(stored).To(ConsistOf(
				HaveField("Group", Equal(folder)),
				HaveField("Group", BeNil()),
			))
			other := x.createIn(ctx, UniqueChannelName(), nil)
			Expect(x.rename(ctx, other.Key(), name)).To(taken(name))
			Expect(x.move(ctx, folder, other.Key())).To(Succeed())
			Expect(x.rename(ctx, other.Key(), name)).To(SatisfyAll(
				taken(name),
				MatchError(HaveSuffix(" in the same group")),
			))
		})

		DescribeTable("Should retrieve the channel of its name in its folder again",
			func(ctx SpecContext, inFolder, first bool) {
				name := UniqueChannelName()
				if !first {
					x.createIn(ctx, name, place(!inFolder))
				}
				expected := x.createIn(ctx, name, place(inFolder))
				if first {
					x.createIn(ctx, name, place(!inFolder))
				}
				Expect(createAgain(ctx, name, place(inFolder)).Key()).
					To(Equal(expected.Key()))
			},
			Entry("at the top level, made first", false, true),
			Entry("at the top level, made last", false, false),
			Entry("in a folder, made last", true, false),
			Entry("in a folder, made first", true, true),
		)

		It("Should create a top-level channel again when only a folder holds its name",
			func(ctx SpecContext) {
				grouped := x.createIn(ctx, UniqueChannelName(), folder)
				again := createAgain(ctx, grouped.Handle, nil)
				Expect(again.Key().Assigned()).To(BeTrue())
				Expect(again.Key()).ToNot(Equal(grouped.Key()))
				Expect(again.Group).To(BeNil())
			})

		DescribeTable("Should refuse one handle twice in one folder in one create",
			func(ctx SpecContext, inFolder bool) {
				name := UniqueChannelName()
				Expect(x.createMany(
					ctx,
					virtualIn(name, place(inFolder)),
					virtualIn(name, place(inFolder)),
				)).To(SatisfyAll(
					MatchError(ContainSubstring(
						"duplicate channel handle "+name+" in request",
					)),
					refusedAt(1),
				))
			},
			Entry("at the top level", false),
			Entry("in a folder", true),
		)

		It("Should name the position of a taken name", func(ctx SpecContext) {
			held := x.createIn(ctx, UniqueChannelName(), nil)
			Expect(x.createMany(
				ctx,
				virtualIn(UniqueChannelName(), nil),
				virtualIn(held.Handle, nil),
			)).To(refusedAt(1))
		})

		It("Should fail one of two concurrent creates into one name", func(
			ctx SpecContext,
		) {
			name := UniqueChannelName()
			var (
				wg   sync.WaitGroup
				errs = make([]error, 2)
			)
			for i := range errs {
				wg.Go(func() {
					ch := virtualIn(name, nil)
					errs[i] = x.create(ctx, &ch)
				})
			}
			wg.Wait()
			Expect(lo.Compact(errs)).To(ConsistOf(taken(name)))
			Expect(x.svc.NewRetrieve().
				Where(channel.MatchHandles(name)).
				Count(ctx, x.db)).To(Equal(1))
		})

		It("Should refuse one name twice in one transaction and free it after", func(
			ctx SpecContext,
		) {
			name := UniqueChannelName()
			a, b := virtualIn(name, nil), virtualIn(name, nil)
			Expect(x.write(ctx, func(w channel.Writer) error {
				if err := w.Create(ctx, &a); err != nil {
					return err
				}
				return w.Create(ctx, &b)
			})).To(taken(name))
			x.createIn(ctx, name, nil)
		})

		It("Should make the handle from the name when the create gives none", func(
			ctx SpecContext,
		) {
			name := "Tank Pressure " + UniqueChannelName()
			ch := virtualIn("", nil)
			ch.Name = name
			Expect(x.create(ctx, &ch)).To(Succeed())
			stored := x.stored(ctx, ch.Key())
			Expect(stored.Name).To(Equal(name))
			Expect(stored.Handle).
				To(Equal(strings.ToLower(strings.ReplaceAll(name, " ", "_"))))
		})

		It("Should refuse a name whose handle a channel holds, and add no number",
			func(ctx SpecContext) {
				held := x.createIn(ctx, UniqueChannelName(), nil)
				ch := virtualIn("", nil)
				ch.Name = held.Handle
				Expect(x.create(ctx, &ch)).To(SatisfyAll(
					taken(held.Handle),
					refusedAt(0),
				))
			})

		It("Should retrieve the channel whose handle the name gives", func(
			ctx SpecContext,
		) {
			name := "Tank Pressure " + UniqueChannelName()
			first, second := virtualIn("", nil), virtualIn("", nil)
			first.Name, second.Name = name, name
			Expect(x.create(ctx, &first, channel.RetrieveIfExists())).To(Succeed())
			Expect(x.create(ctx, &second, channel.RetrieveIfExists())).To(Succeed())
			Expect(second.Key()).To(Equal(first.Key()))
		})

		It("Should let two channels share a name", func(ctx SpecContext) {
			a, b := virtualIn(
				UniqueChannelName(),
				nil,
			), virtualIn(
				UniqueChannelName(),
				nil,
			)
			a.Name, b.Name = "Tank Pressure", "Tank Pressure"
			Expect(x.createMany(ctx, a, b)).To(Succeed())
		})

		It("Should refuse a name with no letter or digit of a handle", func(
			ctx SpecContext,
		) {
			ch := virtualIn("", nil)
			ch.Name = "\u538B\u529B"
			Expect(x.create(ctx, &ch)).To(SatisfyAll(
				refusedAt(0),
				MatchError(ContainSubstring("give the channel a handle")),
			))
		})

		It("Should refuse a channel with no name and no handle", func(
			ctx SpecContext,
		) {
			ch := virtualIn("", nil)
			Expect(x.create(ctx, &ch)).To(SatisfyAll(
				refusedAt(0),
				MatchError(ContainSubstring("handle: required")),
			))
		})

		It("Should refuse the handle of a folder beside it, and not the name", func(
			ctx SpecContext,
		) {
			key := x.folder(ctx, "Stand "+UniqueChannelName(), nil)
			var g group.Group
			Expect(x.groups.NewRetrieve().
				Where(group.MatchKeys(*key)).
				Entry(&g).
				Exec(ctx, x.db)).To(Succeed())
			ch := virtualIn(g.Handle, nil)
			Expect(x.create(ctx, &ch)).To(MatchError(
				"0.handle: " + takenText("group", g.Handle, nil),
			))
			Expect(x.writeGroups(ctx, func(w group.Writer) error {
				return w.ChangeHandle(ctx, g.Key, UniqueChannelName())
			})).To(Succeed())
			x.createIn(ctx, g.Handle, nil)
		})

		It("Should give Arc the channel at the top level of a name in two folders",
			func(ctx SpecContext) {
				name := UniqueChannelName()
				x.createIn(ctx, name, folder)
				top := x.createIn(ctx, name, nil)
				sym := MustSucceed(resolver.New(x.svc, x.db, nil).Resolve(ctx, name))
				Expect(channel.Key(sym.ID)).To(Equal(top.Key()))
			})
	})

	Describe("Rename", func() {
		// renamed creates a channel with the handle h and the name from in a folder of
		// its own, applies acts to it, and returns the stored channel.
		renamed := func(
			ctx SpecContext, h, from string, acts ...channel.Action,
		) channel.Channel {
			GinkgoHelper()
			ch := virtualIn(h, x.folder(ctx, UniqueChannelName(), nil))
			ch.Name = from
			Expect(x.create(ctx, &ch)).To(Succeed())
			Expect(x.apply(ctx, ch.Key(), acts...)).To(Succeed())
			return x.stored(ctx, ch.Key())
		}
		set := func(field, value string) channel.Action {
			return channel.NewSetAction(
				channel.SetPayload{Path: []string{field}, Value: value},
			)
		}

		DescribeTable("Should move a handle that the shown text gives",
			func(ctx SpecContext, h, from, to, want string) {
				ch := renamed(ctx, h, from, set("name", to))
				Expect(ch.Name).To(Equal(to))
				Expect(ch.Handle).To(Equal(want))
			},
			Entry("from its name", "thrust_lbf", "Thrust (lbf)", "Main", "main"),
			Entry("from its handle, with no name", "pt_01", "", "Ox tank", "ox_tank"),
			Entry(
				"in another case, as an upgrade leaves it",
				"Ox_Tank_PT", "", "Ox tank pressure", "ox_tank_pressure",
			),
			Entry(
				"that no name gives, with no name", "Tank__PT_", "", "Fuel", "fuel",
			),
		)

		DescribeTable("Should keep a handle",
			func(ctx SpecContext, h, from, to string) {
				ch := renamed(ctx, h, from, set("name", to))
				Expect(ch.Name).To(Equal(to))
				Expect(ch.Handle).To(Equal(h))
			},
			Entry("that a person set", "pt_01", "Ox tank pressure", "Fuel tank"),
			Entry("with a number that the Core never adds", "ox_2", "Ox", "Fuel"),
			Entry("that the new name gives too", "Ox_Tank", "", "Ox tank"),
			Entry("when the name goes", "ox_tank", "Ox tank", ""),
			Entry("when the new name gives none", "ox_tank", "Ox tank", "\u538B\u529B"),
		)

		It("Should keep a handle that the same change sets", func(ctx SpecContext) {
			for _, h := range []string{"valve", "ox_tank"} {
				ch := renamed(
					ctx, "ox_tank", "Ox tank", set("handle", h), set("name", "Fuel"),
				)
				Expect(ch.Handle).To(Equal(h))
				Expect(ch.Name).To(Equal("Fuel"))
			}
		})

		It("Should save the name and keep the handle when the new one is taken", func(
			ctx SpecContext,
		) {
			g := x.folder(ctx, UniqueChannelName(), nil)
			x.createIn(ctx, "Fuel_Tank", g)
			ch := x.createIn(ctx, "ox_tank", g)
			next := ch
			next.Name = "Fuel tank"
			placed, added := MustSucceed2(
				x.svc.Place(ctx, x.db, ch, next, set("name", next.Name)),
			)
			Expect(placed).To(Equal(next))
			Expect(added).To(BeEmpty())
			Expect(x.apply(ctx, ch.Key(), set("name", next.Name))).To(Succeed())
			Expect(x.stored(ctx, ch.Key())).To(SatisfyAll(
				HaveField("Name", "Fuel tank"), HaveField("Handle", "ox_tank"),
			))
		})

		It("Should return the new handle as an action that the Core added", func(
			ctx SpecContext,
		) {
			g := x.folder(ctx, UniqueChannelName(), nil)
			ch := x.createIn(ctx, "ox_tank", g)
			var added []channel.Action
			Expect(x.write(ctx, func(w channel.Writer) (err error) {
				added, err = w.Apply(ctx, ch.Key(), set("name", "Fuel tank"))
				return err
			})).To(Succeed())
			Expect(added).To(ConsistOf(set("handle", "fuel_tank")))
		})

		It("Should keep the handle of a built-in channel", func(ctx SpecContext) {
			builtin := virtualIn(UniqueChannelName(), nil)
			Expect(x.write(ctx, func(w channel.Writer) error {
				return w.Declare(ctx, &builtin)
			})).To(Succeed())
			Expect(x.apply(ctx, builtin.Key(), set("name", "Metrics"))).To(Succeed())
			Expect(x.stored(ctx, builtin.Key())).To(SatisfyAll(
				HaveField("Name", "Metrics"), HaveField("Handle", builtin.Handle),
			))
		})
	})

	Describe("Follow", func() {
		set := func(field, value string) channel.Action {
			return channel.NewSetAction(
				channel.SetPayload{Path: []string{field}, Value: value},
			)
		}

		It("Should return the new handle and store nothing", func(ctx SpecContext) {
			ch := x.createIn(ctx, "ox_tank", x.folder(ctx, UniqueChannelName(), nil))
			next, follow := MustSucceed2(
				x.svc.Follow(ctx, x.db, ch.Key(), nil, set("name", "Fuel tank")),
			)
			Expect(next.Handle).To(Equal("fuel_tank"))
			Expect(next.Name).To(Equal("Fuel tank"))
			Expect(follow).To(Equal(&impact.Follow{Handle: "fuel_tank"}))
			Expect(x.stored(ctx, ch.Key())).To(Equal(ch))
		})

		DescribeTable("Should return nothing for a handle that does not follow",
			func(ctx SpecContext, acts ...channel.Action) {
				ch := x.createIn(ctx, "pt_01", x.folder(ctx, UniqueChannelName(), nil))
				Expect(x.apply(ctx, ch.Key(), set("name", "Ox tank"), set(
					"handle", "pt_01",
				))).To(Succeed())
				next, follow := MustSucceed2(
					x.svc.Follow(ctx, x.db, ch.Key(), nil, acts...),
				)
				Expect(next.Handle).To(Equal("pt_01"))
				Expect(follow).To(BeNil())
			},
			Entry("with no change"),
			Entry("that a person set", set("name", "Fuel tank")),
		)

		It("Should name the holder of the new handle when allowed accepts it", func(
			ctx SpecContext,
		) {
			g := x.folder(ctx, UniqueChannelName(), nil)
			holder := x.createIn(ctx, "Fuel_Tank", g)
			ch := x.createIn(ctx, "ox_tank", g)
			for _, allow := range []bool{true, false} {
				next, follow := MustSucceed2(x.svc.Follow(
					ctx, x.db, ch.Key(), func(id resource.ID) (bool, error) {
						Expect(id).To(Equal(channel.ResourceID(holder.Key())))
						return allow, nil
					}, set("name", "Fuel tank"),
				))
				Expect(next.Handle).To(Equal("ox_tank"))
				want := &impact.Follow{Handle: "fuel_tank", Stays: true}
				if allow {
					want.Holder = new(channel.ResourceID(holder.Key()))
				}
				Expect(follow).To(Equal(want))
			}
		})

		It("Should keep the handle for a path that no channel can have", func(
			ctx SpecContext,
		) {
			ch := x.createIn(ctx, UniqueChannelName(), nil)
			next, follow := MustSucceed2(
				x.svc.Follow(ctx, x.db, ch.Key(), nil, set("name", "Time")),
			)
			Expect(next.Handle).To(Equal(ch.Handle))
			Expect(follow).To(Equal(&impact.Follow{Handle: "time", Stays: true}))
		})

		It("Should return the error of allowed", func(ctx SpecContext) {
			g := x.folder(ctx, UniqueChannelName(), nil)
			x.createIn(ctx, "fuel_tank", g)
			ch := x.createIn(ctx, "ox_tank", g)
			failed := errors.New("access check failed")
			Expect(x.svc.Follow(ctx, x.db, ch.Key(), func(resource.ID) (bool, error) {
				return false, failed
			}, set("name", "Fuel tank"))).Error().To(MatchError(failed))
		})

		It("Should fail for a channel that does not exist", func(ctx SpecContext) {
			gone := x.createIn(ctx, UniqueChannelName(), nil)
			Expect(x.svc.Follow(ctx, x.db, gone.Key()+1000, nil)).Error().
				To(MatchError(query.ErrNotFound))
		})
	})

	Describe("Case", func() {
		It("Should refuse a handle that differs only in case", func(
			ctx SpecContext,
		) {
			g := x.folder(ctx, UniqueChannelName(), nil)
			x.createIn(ctx, "Ox_Tank_PT", g)
			ch := virtualIn("ox_tank_pt", g)
			Expect(x.create(ctx, &ch)).To(taken("ox_tank_pt"))
			Expect(x.createMany(ctx, virtualIn("tc_1", g), virtualIn("TC_1", g))).
				To(refusedAt(1))
		})

		It("Should let a channel change only the case of its handle", func(
			ctx SpecContext,
		) {
			ch := x.createIn(ctx, "Ox_Tank", x.folder(ctx, UniqueChannelName(), nil))
			Expect(x.rename(ctx, ch.Key(), "ox_tank")).To(Succeed())
			Expect(x.stored(ctx, ch.Key()).Handle).To(Equal("ox_tank"))
		})

		It("Should retrieve the stored channel for a create in another case", func(
			ctx SpecContext,
		) {
			g := x.folder(ctx, UniqueChannelName(), nil)
			ch := x.createIn(ctx, "Ox_Tank", g)
			again := createAgain(ctx, "ox_tank", g)
			Expect(again.Key()).To(Equal(ch.Key()))
			Expect(again.Handle).To(Equal("Ox_Tank"))
		})

		It("Should find a channel by its path and its handle in any case", func(
			ctx SpecContext,
		) {
			name := "Stand_" + UniqueChannelName()
			ch := x.createIn(ctx, "Ox_Tank", x.folder(ctx, name, nil))
			path := strings.ToUpper(MustSucceed(channel.Paths(
				ctx, x.db, []channel.Channel{ch},
			))[0].Folders[0].Handle) + ".OX_tank"
			for _, filter := range []channel.Filter{
				channel.MatchPaths(path),
				channel.And(
					channel.MatchHandles("OX_TANK"), channel.MatchKeys(ch.Key()),
				),
			} {
				var found channel.Channel
				Expect(x.svc.NewRetrieve().
					Where(filter).
					Entry(&found).
					Exec(ctx, x.db)).To(Succeed())
				Expect(found.Key()).To(Equal(ch.Key()))
			}
		})

		It("Should give Arc a channel only in its own case, and name the stored one",
			func(ctx SpecContext) {
				h := "Pt_" + UniqueChannelName()
				ch := x.createIn(ctx, h, nil)
				r := resolver.New(x.svc, x.db, nil)
				Expect(channel.Key(MustSucceed(r.Resolve(ctx, h)).ID)).
					To(Equal(ch.Key()))
				Expect(r.Resolve(ctx, strings.ToUpper(h))).Error().To(SatisfyAll(
					MatchError(query.ErrNotFound),
					MatchError(ContainSubstring(
						`no channel at "`+strings.ToUpper(h)+
							`", but there is one at "`+h+`"`,
					)),
				))
			})
	})

	Describe("CheckHandle", func() {
		It("Should refuse a taken name as the rename and Apply do", func(
			ctx SpecContext,
		) {
			other := x.createIn(ctx, UniqueChannelName(), nil)
			live := x.createIn(ctx, UniqueChannelName(), nil)
			refused := MatchError(
				"0.handle: " + takenText("channel", other.Handle, nil),
			)
			Expect(x.svc.CheckHandle(ctx, x.db, live.Key(), other.Handle, nil)).
				To(refused)
			Expect(x.rename(ctx, live.Key(), other.Handle)).To(refused)
			Expect(applyRename(ctx, live.Key(), other.Handle)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				taken(other.Handle),
			))
		})

		It("Should accept a free name, and the name that the channel holds", func(
			ctx SpecContext,
		) {
			live := x.createIn(ctx, UniqueChannelName(), nil)
			Expect(x.svc.CheckHandle(ctx, x.db, live.Key(), UniqueChannelName(), nil)).
				To(Succeed())
			Expect(x.svc.CheckHandle(ctx, x.db, live.Key(), live.Handle, nil)).
				To(Succeed())
		})

		It("Should ask allowed for the holder, and accept a hidden one", func(
			ctx SpecContext,
		) {
			other := x.createIn(ctx, UniqueChannelName(), nil)
			live := x.createIn(ctx, UniqueChannelName(), nil)
			var asked []resource.ID
			Expect(x.svc.CheckHandle(ctx, x.db, live.Key(), other.Handle, func(
				id resource.ID,
			) (bool, error) {
				asked = append(asked, id)
				return false, nil
			})).To(Succeed())
			Expect(asked).To(Equal([]resource.ID{channel.ResourceID(other.Key())}))
		})

		It("Should return the error of allowed", func(ctx SpecContext) {
			other := x.createIn(ctx, UniqueChannelName(), nil)
			live := x.createIn(ctx, UniqueChannelName(), nil)
			failed := errors.New("access check failed")
			Expect(x.svc.CheckHandle(ctx, x.db, live.Key(), other.Handle, func(
				resource.ID,
			) (bool, error) {
				return false, failed
			})).To(MatchError(failed))
		})

		It("Should refuse an empty name and a built-in channel", func(
			ctx SpecContext,
		) {
			live := x.createIn(ctx, UniqueChannelName(), nil)
			builtin := virtualIn(UniqueChannelName(), nil)
			Expect(x.write(ctx, func(w channel.Writer) error {
				return w.Declare(ctx, &builtin)
			})).To(Succeed())
			required := SatisfyAll(
				refusedAt(0),
				MatchError(ContainSubstring("it cannot be empty")),
			)
			Expect(x.rename(ctx, live.Key(), "")).To(required)
			Expect(x.svc.CheckHandle(ctx, x.db, live.Key(), "", nil)).To(required)
			fixed := MatchError(
				ContainSubstring("cannot change the handle of built-in channel"),
			)
			Expect(x.rename(ctx, builtin.Key(), UniqueChannelName())).To(fixed)
			Expect(x.svc.CheckHandle(
				ctx, x.db, builtin.Key(), UniqueChannelName(), nil,
			)).To(fixed)
		})

		It("Should accept a handle with capitals", func(ctx SpecContext) {
			live := x.createIn(ctx, UniqueChannelName(), nil)
			next := "PT_01_" + UniqueChannelName()
			Expect(x.svc.CheckHandle(ctx, x.db, live.Key(), next, nil)).To(Succeed())
			Expect(x.rename(ctx, live.Key(), next)).To(Succeed())
			Expect(x.stored(ctx, live.Key()).Handle).To(Equal(next))
		})

		DescribeTable("Should refuse a handle that breaks the format on each write",
			func(ctx SpecContext, next string) {
				live, created := x.createIn(ctx, UniqueChannelName(), nil),
					virtualIn(next, nil)
				refused := SatisfyAll(refusedAt(0), MatchError(validate.ErrValidation))
				Expect(x.create(ctx, &created)).To(refused)
				Expect(x.svc.CheckHandle(ctx, x.db, live.Key(), next, nil)).To(refused)
				Expect(x.rename(ctx, live.Key(), next)).To(refused)
				Expect(applyRename(ctx, live.Key(), next)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(Or(
						ContainSubstring("handle: "),
						ContainSubstring("invalid UTF-8"),
					)),
				))
			},
			Entry("a dot", "tank.pressure"),
			Entry("a space", "tank pressure"),
			Entry("a letter outside ASCII", "d\u00E9bit"),
			Entry("a first digit", "1_pressure"),
			Entry("a dash", "tank-pressure"),
			Entry("a keyword", "if"),
			Entry("an invalid byte", "pressure\xff"),
			Entry("more than 128 characters", strings.Repeat("a", 129)),
		)

		It("Should fail for a channel that does not exist", func(ctx SpecContext) {
			gone := x.createIn(ctx, UniqueChannelName(), nil)
			Expect(x.svc.CheckHandle(
				ctx, x.db, gone.Key()+1000, UniqueChannelName(), nil,
			)).To(MatchError(query.ErrNotFound))
		})
	})

	Describe("ChangeHandle", func() {
		It("Should refuse a channel that does not exist", func(ctx SpecContext) {
			gone := x.createIn(ctx, UniqueChannelName(), nil)
			Expect(x.rename(ctx, gone.Key()+1000, UniqueChannelName())).
				To(MatchError(query.ErrNotFound))
		})

		It("Should swap two names through a free name in one transaction", func(
			ctx SpecContext,
		) {
			a := x.createIn(ctx, UniqueChannelName(), nil)
			b := x.createIn(ctx, UniqueChannelName(), nil)
			Expect(x.write(ctx, func(w channel.Writer) error {
				if err := w.ChangeHandle(
					ctx, a.Key(), UniqueChannelName(), false,
				); err != nil {
					return err
				}
				if err := w.ChangeHandle(ctx, b.Key(), a.Handle, false); err != nil {
					return err
				}
				return w.ChangeHandle(ctx, a.Key(), b.Handle, false)
			})).To(Succeed())
			Expect(x.stored(ctx, a.Key()).Handle).To(Equal(b.Handle))
			Expect(x.stored(ctx, b.Key()).Handle).To(Equal(a.Handle))
		})

		It("Should take the name of a channel deleted in the same transaction", func(
			ctx SpecContext,
		) {
			a := x.createIn(ctx, UniqueChannelName(), nil)
			b := x.createIn(ctx, UniqueChannelName(), nil)
			Expect(x.write(ctx, func(w channel.Writer) error {
				if err := w.Delete(ctx, a.Key(), false); err != nil {
					return err
				}
				return w.ChangeHandle(ctx, b.Key(), a.Handle, false)
			})).To(Succeed())
			Expect(x.stored(ctx, b.Key()).Handle).To(Equal(a.Handle))
		})

		It("Should keep the name, and broadcast a set of the handle", func(
			ctx SpecContext,
		) {
			ch, next := virtualIn(UniqueChannelName(), nil), UniqueChannelName()
			ch.Name = "Tank Pressure"
			Expect(x.create(ctx, &ch)).To(Succeed())
			rec := &Recorder[channel.Key, channel.Action]{}
			DeferCleanup(x.svc.Actions().OnChange(rec.Record))
			Expect(x.rename(ctx, ch.Key(), next)).To(Succeed())
			Expect(x.stored(ctx, ch.Key())).To(SatisfyAll(
				HaveField("Handle", next),
				HaveField("Name", "Tank Pressure"),
			))
			Expect(rec.Snapshot()).To(HaveExactElements(
				HaveField("Actions", HaveExactElements(HaveField("Set", HaveValue(
					SatisfyAll(
						HaveField("Path", Equal([]string{"handle"})),
						HaveField("Value", next),
					),
				)))),
			))
		})
	})

	Describe("The rename action", func() {
		It("Should change the name, and keep a handle set by hand", func(
			ctx SpecContext,
		) {
			ch := virtualIn(UniqueChannelName(), nil)
			ch.Name = "Ox Tank"
			Expect(x.create(ctx, &ch)).To(Succeed())
			Expect(x.apply(ctx, ch.Key(), channel.NewRenameAction(
				channel.RenamePayload{Name: "Tank Pressure"},
			))).To(Succeed())
			Expect(x.stored(ctx, ch.Key())).To(SatisfyAll(
				HaveField("Handle", ch.Handle),
				HaveField("Name", "Tank Pressure"),
			))
		})

		It("Should give a built-in channel a name", func(ctx SpecContext) {
			builtin := virtualIn(UniqueChannelName(), nil)
			Expect(x.write(ctx, func(w channel.Writer) error {
				return w.Declare(ctx, &builtin)
			})).To(Succeed())
			Expect(x.apply(ctx, builtin.Key(), channel.NewRenameAction(
				channel.RenamePayload{Name: "Tank Pressure"},
			))).To(Succeed())
			Expect(x.stored(ctx, builtin.Key()).Name).To(Equal("Tank Pressure"))
		})
	})

	Describe("Stored handles that a new channel cannot take", func() {
		// hold creates a channel and stores name for it past the writer.
		hold := func(ctx SpecContext, name string) channel.Channel {
			GinkgoHelper()
			ch := x.createIn(ctx, UniqueChannelName(), nil)
			storeHandle(ctx, x.db, x.svc, ch.Key(), name)
			return ch
		}

		It("Should keep each holder of a duplicate writable", func(ctx SpecContext) {
			name := UniqueChannelName()
			hold(ctx, name)
			b := hold(ctx, name)
			Expect(x.svc.CheckHandle(ctx, x.db, b.Key(), name, nil)).To(Succeed())
			Expect(x.move(ctx, folder, b.Key())).To(Succeed())
			Expect(x.rename(ctx, b.Key(), UniqueChannelName())).To(Succeed())
			Expect(x.rename(ctx, b.Key(), name)).To(Succeed())
			Expect(x.move(ctx, nil, b.Key())).To(taken(name))
		})
	})

	Describe("The path time", func() {
		refused := func(i int) OmegaMatcher {
			return SatisfyAll(refusedAt(i), MatchError(ContainSubstring(
				"%d.handle: 'time' is the time of the samples in a write", i,
			)))
		}

		It("Should refuse a new channel at the top level", func(ctx SpecContext) {
			Expect(x.createMany(
				ctx,
				virtualIn(UniqueChannelName(), nil),
				virtualIn("time", nil),
			)).To(refused(1))
		})

		It("Should refuse a rename to it", func(ctx SpecContext) {
			ch := x.createIn(ctx, UniqueChannelName(), nil)
			Expect(x.rename(ctx, ch.Key(), "time")).To(refused(0))
			Expect(applyRename(ctx, ch.Key(), "time")).To(refused(0))
			Expect(x.stored(ctx, ch.Key()).Handle).To(Equal(ch.Handle))
		})

		It("Should take the name in a folder, and refuse its move out", func(
			ctx SpecContext,
		) {
			g := x.folder(ctx, UniqueChannelName(), nil)
			ch := x.createIn(ctx, "time", g)
			Expect(x.stored(ctx, ch.Key()).Handle).To(Equal("time"))
			Expect(x.move(ctx, nil, ch.Key())).To(refused(0))
			Expect(x.stored(ctx, ch.Key()).Group).To(Equal(g))
		})

		It("Should keep it for a stored channel", func(ctx SpecContext) {
			// The name stays taken, so the channel gets a DB of its own.
			own := openFixture(ctx)
			ch := own.createIn(ctx, UniqueChannelName(), nil)
			storeHandle(ctx, own.db, own.svc, ch.Key(), "time")
			again := virtualIn("time", nil)
			Expect(own.create(ctx, &again, channel.RetrieveIfExists())).
				To(Succeed())
			Expect(again.Key()).To(Equal(ch.Key()))
			Expect(own.rename(ctx, ch.Key(), "time")).To(Succeed())
			Expect(own.stored(ctx, ch.Key()).Handle).To(Equal("time"))
		})
	})
})

// These specs count keys, so no other spec creates channels in their DB.
var _ = Describe("Keys of a refused create", Ordered, ContinueOnFailure, func() {
	var (
		x      fixture
		folder *group.Key
		first  channel.Channel
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		x = openFixture(ctx)
		folder = x.folder(ctx, UniqueChannelName(), nil)
	})
	BeforeEach(func(ctx SpecContext) {
		first = x.createIn(ctx, UniqueChannelName(), nil)
	})
	// expectNoKeyUsed checks that a new channel gets the key after first.
	expectNoKeyUsed := func(ctx SpecContext) {
		GinkgoHelper()
		next := x.createIn(ctx, UniqueChannelName(), nil)
		Expect(next.Key()).To(Equal(first.Key() + 1))
	}

	DescribeTable("Should use no key for a name that a folder holds",
		func(ctx SpecContext, inFolder bool) {
			var parent *group.Key
			if inFolder {
				parent = folder
			}
			ch := virtualIn(UniqueChannelName(), parent)
			x.folder(ctx, ch.Handle, parent)
			Expect(x.create(ctx, &ch)).To(MatchError(
				"0.handle: " + takenText("group", ch.Handle, parent),
			))
			expectNoKeyUsed(ctx)
		},
		Entry("at the top level", false),
		Entry("in a folder", true),
	)

	It("Should use no key for a name that a channel holds", func(ctx SpecContext) {
		ch := virtualIn(first.Handle, nil)
		Expect(x.create(ctx, &ch)).To(MatchError(
			"0.handle: " + takenText("channel", first.Handle, nil),
		))
		Expect(x.move(ctx, folder, first.Key())).To(Succeed())
		ch = virtualIn(first.Handle, folder)
		Expect(x.create(ctx, &ch)).To(MatchError(
			"0.handle: " + takenText("channel", first.Handle, folder),
		))
		expectNoKeyUsed(ctx)
	})

	It("Should use no key for 100 channels with one taken name", func(ctx SpecContext) {
		channels := make([]channel.Channel, 100)
		for i := range channels {
			channels[i] = virtualIn(UniqueChannelName(), nil)
		}
		channels[50].Handle = first.Handle
		Expect(x.createMany(ctx, channels...)).To(SatisfyAll(
			refusedAt(50),
			MatchError(ContainSubstring(takenText("channel", first.Handle, nil))),
		))
		expectNoKeyUsed(ctx)
	})
})
