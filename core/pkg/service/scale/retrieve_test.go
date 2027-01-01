// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package scale_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/x/filter"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Retrieve", func() {
	var (
		db    *gorp.DB
		svc   *scale.Service
		mine  []scale.Scale
		names func(ctx SpecContext, q scale.Retrieve) []string
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		svc = MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: db}))
		mine = []scale.Scale{
			{Name: "PT-104", Curve: line, SerialNumber: "88213"},
			{Name: "lc-203", Curve: line, SerialNumber: "40517"},
			{Name: "TC-12", Curve: line},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).CreateMany(ctx, mine)
		})).To(Succeed())
		names = func(ctx SpecContext, q scale.Retrieve) []string {
			GinkgoHelper()
			var res []scale.Scale
			Expect(q.Entries(&res).Exec(ctx, db)).To(Succeed())
			return lo.Map(res, func(s scale.Scale, _ int) string {
				return s.Name
			})
		}
	})
	keys := func() []scale.Key {
		return lo.Map(mine, func(s scale.Scale, _ int) scale.Key {
			return s.Key
		})
	}

	Describe("ByKey", func() {
		It("Should return each scale by key, without the ones that are gone", func(
			ctx SpecContext,
		) {
			Expect(db.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
				Expect(svc.ByKey(ctx, snap, []scale.Key{
					mine[0].Key, uuid.New(), mine[2].Key,
				})).To(Equal(map[scale.Key]scale.Scale{
					mine[0].Key: mine[0], mine[2].Key: mine[2],
				}))
				return nil
			})).To(Succeed())
		})
	})

	Describe("MatchNames", func() {
		It("Should keep the scales with the given names", func(ctx SpecContext) {
			q := svc.NewRetrieve().Where(scale.MatchNames("PT-104", "lc-203"))
			Expect(names(ctx, q)).To(ConsistOf("PT-104", "lc-203"))
		})
	})

	Describe("MatchWhere", func() {
		It("Should keep the scales that a Where selects", func(ctx SpecContext) {
			f := MustSucceed(scale.MatchWhere(scale.Where{
				Key: &filter.Set[scale.Key]{In: keys()[:2]},
			}))
			Expect(names(ctx, svc.NewRetrieve().Where(f))).
				To(ConsistOf("PT-104", "lc-203"))
		})
	})

	Describe("OrderBy", func() {
		DescribeTable(
			"Should walk the scales by name, ignoring case",
			func(ctx SpecContext, dir gorp.Direction, expected []string) {
				q := svc.NewRetrieve().
					Where(scale.MatchKeys(keys()...)).
					OrderBy(scale.OrderByName(dir))
				Expect(names(ctx, q)).To(Equal(expected))
			},
			Entry(
				"ascending",
				gorp.DirectionAsc,
				[]string{"lc-203", "PT-104", "TC-12"},
			),
			Entry(
				"descending",
				gorp.DirectionDesc,
				[]string{"TC-12", "PT-104", "lc-203"},
			),
		)
	})

	Describe("Search", func() {
		It("Should find a scale by part of its name", func(ctx SpecContext) {
			Expect(names(ctx, svc.NewRetrieve().Search("lc-2"))).
				To(Equal([]string{"lc-203"}))
		})

		It("Should find a scale by its serial number", func(ctx SpecContext) {
			Expect(names(ctx, svc.NewRetrieve().Search("88213"))).
				To(Equal([]string{"PT-104"}))
		})
	})
})
