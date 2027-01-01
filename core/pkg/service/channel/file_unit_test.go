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
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	v3 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v3"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("File units", Ordered, func() {
	type (
		uses = []channel.UnitUse
		file = []v3.FileUnit
	)
	const (
		ignored = channel.UnitKey(telem.UnknownUnit)
		// later is the key of a unit after the first one.
		later channel.UnitKey = 55294
	)
	var (
		db  *gorp.DB
		svc *channel.Service
		// plain has no unit, gauge has psi, and moved went from psi to bar. gauge has
		// the highest key and the first path.
		plain, gauge, moved channel.Key
	)
	create := func(ctx context.Context, ch channel.Channel) channel.Key {
		GinkgoHelper()
		ch.DataType, ch.Virtual = telem.Float32T, true
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch.Key()
	}
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		svc = openService(ctx, node, channel.ServiceConfig{})
		plain = create(ctx, channel.Channel{Name: "plain"})
		moved = create(ctx, channel.Channel{
			Name:  "moved",
			Unit:  later,
			Units: map[channel.UnitKey]string{0: "psi", later: "bar"},
		})
		gauge = create(ctx, channel.Channel{
			Name: "gauge", Units: map[channel.UnitKey]string{0: "psi"},
		})
	})
	usesOf := func(
		ctx context.Context,
		file file,
		stored uses,
		keys ...channel.Key,
	) (units uses, settled []channel.Key, err error) {
		err = db.WithTx(ctx, func(tx gorp.Tx) error {
			units, settled, err = svc.NewWriter(tx).UsesOfFile(ctx, file, stored, keys)
			return err
		})
		return units, settled, err
	}

	Describe("FileUnits", func() {
		It("Should name the unit of each channel that has one, by path", func(
			ctx SpecContext,
		) {
			missing := channel.Key(1<<20 | 999_999)
			Expect(svc.FileUnits(
				ctx, db, []channel.Key{moved, plain, gauge, missing, moved}, nil,
			)).To(Equal(file{
				{Channel: gauge, Unit: "psi"}, {Channel: moved, Unit: "bar"},
			}))
		})

		It("Should name the unit that the program keeps or ignores", func(
			ctx SpecContext,
		) {
			Expect(svc.FileUnits(
				ctx,
				db,
				[]channel.Key{gauge, moved},
				uses{{Channel: moved, Unit: 0}, {Channel: gauge, Unit: ignored}},
			)).To(Equal(file{{Channel: gauge}, {Channel: moved, Unit: "psi"}}))
		})

		It("Should return nil for no channel with a unit", func(ctx SpecContext) {
			Expect(svc.FileUnits(ctx, db, []channel.Key{plain}, nil)).To(BeNil())
			Expect(svc.FileUnits(ctx, db, nil, nil)).To(BeNil())
		})
	})

	Describe("UsesOfFile", func() {
		DescribeTable("Should read the unit of a new program",
			func(ctx SpecContext, unit string, expected ...channel.UnitKey) {
				units, settled, err := usesOf(
					ctx, file{{Channel: moved, Unit: unit}}, nil,
				)
				Expect(err).ToNot(HaveOccurred())
				Expect(settled).To(ConsistOf(moved))
				var found []channel.UnitKey
				for _, u := range units {
					Expect(u.Channel).To(Equal(moved))
					found = append(found, u.Unit)
				}
				Expect(found).To(HaveExactElements(expected))
			},
			Entry("that the channel has now", "bar"),
			Entry("that the channel had", "psi", channel.UnitKey(0)),
			Entry("that the program is older than", "", ignored),
		)

		It("Should give a channel a unit that it never had", func(ctx SpecContext) {
			key := create(ctx, channel.Channel{
				Name: "fresh", Units: map[channel.UnitKey]string{0: "psi"},
			})
			units, _, err := usesOf(ctx, file{{Channel: key, Unit: "kPa"}}, nil)
			Expect(err).ToNot(HaveOccurred())
			Expect(units).To(HaveLen(1))
			stored := retrieveChannel(ctx, svc, db, key)
			Expect(stored.Units).To(HaveKeyWithValue(units[0].Unit, "kPa"))
			Expect(stored.UnitText()).To(Equal("psi"))
		})

		It("Should keep the units of a program when the file has no list", func(
			ctx SpecContext,
		) {
			stored := uses{{Channel: moved, Unit: 0}}
			units, settled, err := usesOf(ctx, nil, stored, moved, gauge)
			Expect(err).ToNot(HaveOccurred())
			Expect(units).To(Equal(stored))
			Expect(settled).To(ConsistOf(moved, gauge))
		})

		It("Should keep an entry for the unit that the channel has now", func(
			ctx SpecContext,
		) {
			stored := uses{{Channel: moved, Unit: later}}
			units, settled, err := usesOf(ctx, file{
				{Channel: moved, Unit: "bar"}, {Channel: gauge, Unit: "psi"},
			}, stored, gauge, moved)
			Expect(err).ToNot(HaveOccurred())
			Expect(units).To(Equal(stored))
			Expect(settled).To(ConsistOf(moved, gauge))
		})

		It("Should replace the units that the file changes", func(ctx SpecContext) {
			units, _, err := usesOf(
				ctx,
				file{{Channel: moved, Unit: "bar"}},
				uses{{Channel: moved, Unit: 0}},
				moved,
			)
			Expect(err).ToNot(HaveOccurred())
			Expect(units).To(BeEmpty())
		})

		It("Should keep the unit of a channel that the file does not name", func(
			ctx SpecContext,
		) {
			units, settled, err := usesOf(
				ctx,
				file{{Channel: gauge, Unit: ""}},
				uses{{Channel: moved, Unit: 0}},
				gauge,
				moved,
			)
			Expect(err).ToNot(HaveOccurred())
			Expect(units).To(Equal(
				uses{{Channel: moved, Unit: 0}, {Channel: gauge, Unit: ignored}},
			))
			Expect(settled).To(ConsistOf(moved, gauge))
		})

		It("Should skip a channel with no unit and one that does not exist", func(
			ctx SpecContext,
		) {
			units, _, err := usesOf(ctx, file{
				{Channel: plain, Unit: "psi"}, {Channel: 1<<20 | 999_999, Unit: "psi"},
			}, nil)
			Expect(err).ToNot(HaveOccurred())
			Expect(units).To(BeEmpty())
		})

		It("Should refuse a text that is no unit, with its path", func(
			ctx SpecContext,
		) {
			_, _, err := usesOf(ctx, file{{Channel: gauge, Unit: "p\nsi"}}, nil)
			Expect(err).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(HavePrefix("units.")),
			))
		})
	})

	It("Should pin the first unit of each channel that moved", func(ctx SpecContext) {
		Expect(svc.PinFirstUnits(
			ctx, db, nil, []channel.Key{plain, gauge, moved},
		)).To(Equal(uses{{Channel: moved, Unit: 0}}))
		named := uses{{Channel: moved, Unit: ignored}}
		Expect(svc.PinFirstUnits(ctx, db, named, []channel.Key{moved})).
			To(Equal(named))
	})
})
