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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("The stored shape of a created channel", func() {
	create := func(ctx SpecContext, chs ...*channel.Channel) error {
		GinkgoHelper()
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			w := svc.NewWriter(tx)
			for _, ch := range chs {
				if err := w.Create(ctx, ch); err != nil {
					return err
				}
			}
			return nil
		})
	}

	It(
		"Should refuse an index channel that does not store timestamps",
		func(ctx SpecContext) {
			ch := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Int64T,
				IsIndex:  true,
			}
			Expect(create(ctx, &ch)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("index channel must be of type timestamp")),
			))
		},
	)

	It("Should refuse a data channel with no index", func(ctx SpecContext) {
		ch := channel.Channel{Name: UniqueChannelName(), DataType: telem.Float32T}
		Expect(create(ctx, &ch)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("non-indexed channel must have an index")),
		))
	})

	It(
		"Should refuse a data channel whose index is not an index channel",
		func(ctx SpecContext) {
			ix := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.TimestampT,
				IsIndex:  true,
			}
			other := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.TimestampT,
			}
			Expect(create(ctx, &ix)).To(Succeed())
			other.LocalIndex = ix.LocalKey
			Expect(create(ctx, &other)).To(Succeed())
			data := channel.Channel{
				Name:       UniqueChannelName(),
				DataType:   telem.Float32T,
				LocalIndex: other.LocalKey,
			}
			Expect(create(ctx, &data)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("is not an index")),
			))
		},
	)

	It(
		"Should refuse a data channel whose index does not exist",
		func(ctx SpecContext) {
			data := channel.Channel{
				Name:       UniqueChannelName(),
				DataType:   telem.Float32T,
				LocalIndex: 1 << 20,
			}
			Expect(
				create(ctx, &data),
			).To(MatchError(ContainSubstring("does not exist")))
		},
	)

	It(
		"Should create an index and its data channel in one call",
		func(ctx SpecContext) {
			ix := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.TimestampT,
				IsIndex:  true,
			}
			Expect(create(ctx, &ix)).To(Succeed())
			data := channel.Channel{
				Name:       UniqueChannelName(),
				DataType:   telem.Float32T,
				LocalIndex: ix.LocalKey,
			}
			Expect(create(ctx, &data)).To(Succeed())
		},
	)
})
