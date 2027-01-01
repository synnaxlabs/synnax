// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package resolver_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("WithChanges", func() {
	var pressure, other channel.Channel
	BeforeEach(func(ctx SpecContext) {
		chs := []channel.Channel{
			{Handle: UniqueChannelName(), Units: map[channel.UnitKey]string{0: "psi"}},
			{Handle: UniqueChannelName(), Units: map[channel.UnitKey]string{0: "psi"}},
		}
		for i := range chs {
			chs[i].Virtual, chs[i].DataType = true, telem.Float64T
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).CreateMany(ctx, &chs)
		})).To(Succeed())
		pressure, other = chs[0], chs[1]
	})
	unitOf := func(sym *symbol.Symbol) string {
		GinkgoHelper()
		u := sym.Type.Unwrap().Unit
		Expect(u).ToNot(BeNil())
		return u.Name
	}
	relabeled := func(units ...channel.UnitUse) symbol.Resolver {
		GinkgoHelper()
		return resolver.WithChanges(
			resolver.New(svc, db, nil, units...),
			channel.Changes{
				{
					Prev: pressure,
					Next: MustSucceed(channel.LabelUnit(pressure, 0, "bar")),
				},
			},
			units...,
		)
	}

	It("Should give the channel its new unit by name and by key", func(
		ctx SpecContext,
	) {
		r := relabeled()
		Expect(unitOf(MustSucceed(r.Resolve(ctx, pressure.Handle)))).To(Equal("bar"))
		Expect(unitOf(MustSucceed(r.ResolveKey(ctx, uint32(pressure.Key()))))).
			To(Equal("bar"))
	})

	It("Should give each of several channels its new type", func(ctx SpecContext) {
		retyped := other
		retyped.DataType = telem.Int16T
		r := resolver.WithChanges(
			resolver.New(svc, db, nil),
			channel.Changes{
				{
					Prev: pressure,
					Next: MustSucceed(channel.LabelUnit(pressure, 0, "bar")),
				},
				{Prev: other, Next: retyped},
			},
		)
		Expect(unitOf(MustSucceed(r.Resolve(ctx, pressure.Handle)))).To(Equal("bar"))
		Expect(MustSucceed(r.Resolve(ctx, other.Handle)).Type.Unwrap().Kind).
			To(Equal(types.KindI16))
	})

	It("Should return the resolver for no changes", func() {
		r := resolver.New(svc, db, nil)
		Expect(resolver.WithChanges(r, nil)).To(BeIdenticalTo(r))
	})

	It("Should leave the unit of another channel", func(ctx SpecContext) {
		Expect(unitOf(MustSucceed(relabeled().Resolve(ctx, other.Handle)))).
			To(Equal("psi"))
	})

	It("Should leave a channel whose unit the program ignores", func(ctx SpecContext) {
		sym := MustSucceed(relabeled(channel.UnitUse{
			Channel: pressure.Key(), Unit: channel.UnitKey(telem.UnknownUnit),
		}).Resolve(ctx, pressure.Handle))
		Expect(sym.Type.Unwrap().Unit).To(BeNil())
	})

	It("Should return the error of a name with no channel", func(ctx SpecContext) {
		Expect(relabeled().Resolve(ctx, "relabel_none")).Error().
			To(MatchError(query.ErrNotFound))
	})
})
