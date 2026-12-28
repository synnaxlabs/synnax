// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package group_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("NumberDuplicateNames", func() {
	var (
		low  = uuid.MustParse("00000000-0000-4000-8000-000000000001")
		high = uuid.MustParse("00000000-0000-4000-8000-000000000002")
	)
	// number stores two groups of scope named Series, as an older release did, and
	// returns the renames of a service whose built-in groups are builtins.
	number := func(
		ctx SpecContext,
		scope resource.Type,
		builtins ...group.Key,
	) []group.Rename {
		GinkgoHelper()
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		svc := MustOpen(group.OpenService(ctx, group.ServiceConfig{
			DB: db, NameRules: nameRules, Builtins: builtins,
		}))
		Expect(gorp.WrapWriter[group.Key, *group.Group](db).Set(
			ctx,
			&group.Group{Key: low, Name: "Series", Scope: scope},
			&group.Group{Key: high, Name: "Series", Scope: scope},
		)).To(Succeed())
		var renames []group.Rename
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			var err error
			renames, err = svc.NumberDuplicateNames(ctx, tx)
			return err
		})).To(Succeed())
		return renames
	}
	renamed := func(key group.Key) []group.Rename {
		return []group.Rename{
			{ID: group.ResourceID(key), From: "Series", To: "Series (1)"},
		}
	}

	It("Should keep the name of the group with the lowest key", func(ctx SpecContext) {
		Expect(number(ctx, resource.TypeColor)).To(Equal(renamed(high)))
	})

	It("Should keep the name of a built-in group", func(ctx SpecContext) {
		Expect(number(ctx, resource.TypeColor, high)).To(Equal(renamed(low)))
	})

	It("Should pass over the groups of a scope with a name rule", func(
		ctx SpecContext,
	) {
		Expect(number(ctx, resource.TypeChannel)).To(BeEmpty())
	})
})
