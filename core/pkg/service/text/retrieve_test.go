// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package text_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/text"
	"github.com/synnaxlabs/x/filter"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Retrieve", func() {
	var (
		db   *gorp.DB
		svc  *text.Service
		mine []text.Style
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		svc = MustOpen(text.OpenService(ctx, text.ServiceConfig{DB: db}))
		mine = []text.Style{
			{Name: "Caption", Size: 9, Weight: 300},
			{Name: "axis", Size: 11, Weight: 400},
			{Name: "Banner", Size: 33, Weight: 600},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).CreateMany(ctx, mine)
		})).To(Succeed())
	})
	names := func(ctx SpecContext, q text.Retrieve) []string {
		GinkgoHelper()
		var res []text.Style
		Expect(q.Entries(&res).Exec(ctx, db)).To(Succeed())
		return lo.Map(res, func(s text.Style, _ int) string { return s.Name })
	}
	keys := func() []text.Key {
		return lo.Map(mine, func(s text.Style, _ int) text.Key { return s.Key })
	}

	Describe("MatchNames", func() {
		It("Should keep the text styles with the given names", func(ctx SpecContext) {
			q := svc.NewRetrieve().Where(text.MatchNames("Banner", "Title"))
			Expect(names(ctx, q)).To(ConsistOf("Banner", "Title"))
		})
	})

	Describe("MatchWhere", func() {
		It("Should keep the text styles that a Where selects", func(ctx SpecContext) {
			f := MustSucceed(text.MatchWhere(text.Where{
				Key: &filter.Set[text.Key]{In: keys()[:2]},
			}))
			Expect(names(ctx, svc.NewRetrieve().Where(f))).
				To(ConsistOf("Caption", "axis"))
		})
	})

	Describe("OrderBy", func() {
		DescribeTable("Should walk the text styles by name, ignoring case",
			func(ctx SpecContext, dir gorp.Direction, expected []string) {
				q := svc.NewRetrieve().
					Where(text.MatchKeys(keys()...)).
					OrderBy(text.OrderByName(dir))
				Expect(names(ctx, q)).To(Equal(expected))
			},
			Entry(
				"ascending",
				gorp.DirectionAsc,
				[]string{"axis", "Banner", "Caption"},
			),
			Entry(
				"descending",
				gorp.DirectionDesc,
				[]string{"Caption", "Banner", "axis"},
			),
		)
	})

	Describe("Search", func() {
		It("Should find a text style by part of its name", func(ctx SpecContext) {
			Expect(names(ctx, svc.NewRetrieve().Search("capt"))).
				To(Equal([]string{"Caption"}))
		})
	})
})
