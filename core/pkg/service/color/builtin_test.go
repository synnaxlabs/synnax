// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package color_test

import (
	"fmt"
	"slices"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	v0 "github.com/synnaxlabs/synnax/pkg/service/color/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	xcolor "github.com/synnaxlabs/x/color"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Built-in named colors", func() {
	var (
		db     *gorp.DB
		groups *group.Service
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		groups = MustOpen(
			group.OpenService(
				ctx,
				group.ServiceConfig{DB: db, NameRules: channeltestutil.NameRules()},
			),
		)
	})
	open := func(ctx SpecContext) *color.Service {
		GinkgoHelper()
		return MustOpen(
			color.OpenService(ctx, color.ServiceConfig{DB: db, Group: groups}),
		)
	}
	palette := func(ctx SpecContext) (group.Group, error) {
		var g group.Group
		err := groups.NewRetrieve().
			Where(group.MatchNames("Series")).
			Where(group.MatchScopes(resource.TypeColor)).
			Entry(&g).
			Exec(ctx, db)
		return g, err
	}
	series := func(ctx SpecContext, svc *color.Service) []color.Named {
		GinkgoHelper()
		g := MustSucceed(palette(ctx))
		var named []color.Named
		Expect(svc.NewRetrieve().
			Where(MustSucceed(color.MatchWhere(color.Where{Groups: []group.Key{g.Key}}))).
			Entries(&named).
			Exec(ctx, db)).To(Succeed())
		return named
	}
	byName := func(named []color.Named, name string) color.Named {
		GinkgoHelper()
		n := MustBeOK(
			lo.Find(named, func(n color.Named) bool { return n.Name == name }),
		)
		return n
	}
	hex := func(c xcolor.Color) string {
		return fmt.Sprintf("#%02X%02X%02X", c.R, c.G, c.B)
	}

	It("Should list the values that a new Core stores", func(ctx SpecContext) {
		stored := series(ctx, open(ctx))
		for i := range stored {
			Expect(stored[i].Handle).ToNot(BeEmpty())
			stored[i].Handle = ""
		}
		Expect(color.Builtins()).To(ConsistOf(stored))
	})

	It("Should list the color of an old gauge with no color first", func() {
		first := color.Builtins()[0]
		Expect(first.Key).To(Equal(v0.Series1))
		Expect(first.Name).To(Equal("Series 1"))
	})

	It("Should not let a change to one list reach the next", func() {
		first := color.Builtins()
		first[0].Name = "Changed"
		*first[0].Dark = xcolor.Color{}
		next := color.Builtins()
		Expect(next[0].Name).To(Equal("Series 1"))
		Expect(*next[0].Dark).ToNot(Equal(xcolor.Color{}))
	})

	Describe("Series", func() {
		It("Should list the series colors by position", func(ctx SpecContext) {
			svc := open(ctx)
			keys := lo.Map(color.Builtins(), func(n color.Named, _ int) color.Key {
				return n.Key
			})
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.NewWriter(tx).Apply(ctx, keys[3], color.NewSetAction(
					color.SetPayload{Path: []string{"position"}, Value: "Zz"},
				))
				return err
			})).To(Succeed())
			moved := slices.Concat(keys[3:4], keys[:3], keys[4:])
			Expect(svc.Series(ctx, db)).To(Equal(moved))
		})

		It("Should list a series color with no position last", func(ctx SpecContext) {
			svc := open(ctx)
			g := MustSucceed(palette(ctx))
			extra := color.Named{
				Name:  "Extra",
				Light: MustSucceed(xcolor.Parse("#123456")),
				Group: &g.Key,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &extra)
			})).To(Succeed())
			keys := MustSucceed(svc.Series(ctx, db))
			Expect(keys).To(HaveLen(17))
			Expect(keys[16]).To(Equal(extra.Key))
		})
	})

	It("Should create 16 series colors in the Series palette", func(ctx SpecContext) {
		named := series(ctx, open(ctx))
		Expect(named).To(HaveLen(16))
		Expect(lo.Map(named, func(n color.Named, _ int) string { return n.Name })).
			To(ConsistOf(lo.Times(16, func(i int) string {
				return fmt.Sprintf("Series %d", i+1)
			})))
	})

	It("Should place the series colors in order", func(ctx SpecContext) {
		named := series(ctx, open(ctx))
		Expect(*byName(named, "Series 1").Position).To(Equal("a0"))
		Expect(*byName(named, "Series 10").Position).To(Equal("a9"))
		Expect(*byName(named, "Series 11").Position).To(Equal("aA"))
		Expect(*byName(named, "Series 16").Position).To(Equal("aF"))
	})

	It("Should give each series color a light and a dark value", func(ctx SpecContext) {
		named := series(ctx, open(ctx))
		blue := byName(named, "Series 2")
		Expect(hex(blue.Light)).To(Equal("#099BE9"))
		Expect(blue.Dark).ToNot(BeNil())
		Expect(hex(*blue.Dark)).To(Equal("#20A4F3"))
		last := byName(named, "Series 16")
		Expect(hex(last.Light)).To(Equal("#7C5F06"))
		Expect(hex(*last.Dark)).To(Equal("#B99A51"))
	})

	It(
		"Should keep an edited built-in when the Core opens again",
		func(ctx SpecContext) {
			svc := open(ctx)
			first := byName(series(ctx, svc), "Series 1")
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.NewWriter(tx).Apply(ctx, first.Key, color.NewSetAction(
					color.SetPayload{Path: []string{"name"}, Value: "Coolant"},
				))
				return err
			})).To(Succeed())
			Expect(svc.Close()).To(Succeed())
			named := series(ctx, open(ctx))
			Expect(named).To(HaveLen(16))
			Expect(byName(named, "Coolant").Key).To(Equal(first.Key))
		},
	)

	It("Should keep the name of a built-in when it numbers duplicates", func(
		ctx SpecContext,
	) {
		svc := open(ctx)
		// A lower key than that of each built-in.
		key := uuid.MustParse("00000000-0000-4000-8000-000000000001")
		mine := color.Named{
			Key:   key,
			Name:  "Series 1",
			Group: new(MustSucceed(palette(ctx)).Key),
		}
		Expect(gorp.WrapWriter[color.Key, *color.Named](db).Set(ctx, &mine)).
			To(Succeed())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			Expect(svc.NumberDuplicateNames(ctx, tx)).To(Equal([]group.Rename{
				{ID: color.ResourceID(key), From: "Series 1", To: "Series 1 (1)"},
			}))
			return nil
		})).To(Succeed())
	})

	It("Should refuse to delete a built-in", func(ctx SpecContext) {
		svc := open(ctx)
		first := byName(series(ctx, svc), "Series 1")
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Delete(ctx, first.Key)
		})).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("cannot delete built-in color Series 1")),
		))
		Expect(series(ctx, svc)).To(HaveLen(16))
	})

	It("Should delete nothing when one key names a built-in", func(ctx SpecContext) {
		svc := open(ctx)
		first := byName(series(ctx, svc), "Series 1")
		tx := DeferClose(db.OpenTx())
		w := svc.NewWriter(tx)
		mine := color.Named{Name: "Breaker", Light: first.Light}
		Expect(w.Create(ctx, &mine)).To(Succeed())
		Expect(w.Delete(ctx, mine.Key, first.Key)).
			To(MatchError(ContainSubstring("cannot delete built-in color Series 1")))
		Expect(svc.NewRetrieve().
			Where(color.MatchKeys(mine.Key)).
			Exists(ctx, tx)).To(BeTrue())
	})

	DescribeTable(
		"Should refuse to move a built-in out of the Series palette",
		func(ctx SpecContext, toPalette bool) {
			svc := open(ctx)
			first := byName(series(ctx, svc), "Series 1")
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				var next any
				if toPalette {
					g := group.Group{Name: "Coolant", Scope: resource.TypeColor}
					if err := groups.NewWriter(tx).Create(ctx, &g); err != nil {
						return err
					}
					next = g.Key
				}
				_, err := svc.NewWriter(tx).Apply(ctx, first.Key, color.NewSetAction(
					color.SetPayload{Path: []string{"group"}, Value: next},
				))
				return err
			})).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"cannot move built-in color Series 1 out of the Series palette",
				)),
			))
			Expect(series(ctx, svc)).To(HaveLen(16))
		},
		Entry("to another palette", true),
		Entry("to no palette", false),
	)

	Describe("Projects", func() {
		var proj project.Project
		BeforeEach(func(ctx SpecContext) {
			projects := MustOpen(
				project.OpenService(ctx, project.ServiceConfig{DB: db}),
			)
			proj = project.Project{Name: uuid.New().String()}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return projects.NewWriter(tx).Create(ctx, &proj)
			})).To(Succeed())
		})

		DescribeTable("Should refuse to move a built-in into a project",
			func(ctx SpecContext, inPalette bool) {
				svc := open(ctx)
				first := byName(series(ctx, svc), "Series 1")
				tx := DeferClose(db.OpenTx())
				if !inPalette {
					Expect(gorp.NewUpdate[color.Key, *color.Named]().
						Where(gorp.MatchKeys[color.Key, *color.Named](first.Key)).
						Change(func(_ gorp.Context, n *color.Named) *color.Named {
							n.Group = nil
							return n
						}).
						Exec(ctx, tx)).To(Succeed())
				}
				Expect(svc.NewWriter(tx).Apply(ctx, first.Key, color.NewSetAction(
					color.SetPayload{Path: []string{"project"}, Value: proj.Key},
				))).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						"cannot move built-in color Series 1 into a project",
					)),
				))
			},
			Entry("from the Series palette", true),
			// An older release could delete the palette and leave its colors in none.
			Entry("from no palette", false),
		)

		It("Should refuse to move the Series palette into a project", func(
			ctx SpecContext,
		) {
			svc := open(ctx)
			g := MustSucceed(palette(ctx))
			tx := DeferClose(db.OpenTx())
			Expect(svc.MoveGroups(
				ctx, tx, []group.Key{g.Key}, new(project.ResourceID(proj.Key)),
			)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(MatchRegexp(
					`cannot move built-in color Series \d+ into a project`,
				)),
			))
		})
	})

	It("Should create only the missing built-ins", func(ctx SpecContext) {
		svc := open(ctx)
		named := series(ctx, svc)
		first := byName(named, "Series 1")
		second := byName(named, "Series 2")
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if _, err := svc.NewWriter(tx).Apply(ctx, second.Key, color.NewSetAction(
				color.SetPayload{Path: []string{"name"}, Value: "Coolant"},
			)); err != nil {
				return err
			}
			// A release that adds a built-in finds it missing, as here.
			return gorp.NewDelete[color.Key, *color.Named]().
				Where(gorp.MatchKeys[color.Key, *color.Named](first.Key)).
				Exec(ctx, tx)
		})).To(Succeed())
		Expect(svc.Close()).To(Succeed())
		named = series(ctx, open(ctx))
		Expect(named).To(HaveLen(16))
		Expect(byName(named, "Series 1")).To(Equal(first))
		Expect(byName(named, "Coolant").Key).To(Equal(second.Key))
	})
})
