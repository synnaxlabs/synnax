// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package driver_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("LastStored", func() {
	var key channel.Key
	create := func(ctx SpecContext) channel.Key {
		GinkgoHelper()
		ch := channel.Channel{Handle: UniqueChannelName(), DataType: telem.Float32T}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch.Key()
	}
	BeforeEach(func(ctx SpecContext) { key = create(ctx) })

	write := func(ctx SpecContext, seconds ...telem.TimeStamp) {
		GinkgoHelper()
		w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
			Keys:           channel.Keys{key},
			Start:          seconds[0] * telem.SecondTS,
			ControlSubject: testSubject,
		}))
		Expect(w.Write(secondsOf(w.Clocks(), key, seconds...))).To(BeTrue())
		Expect(w.Close()).To(Succeed())
	}

	It("Should return the time of the last sample after a write behind it", func(
		ctx SpecContext,
	) {
		write(ctx, 20, 21, 22)
		write(ctx, 1, 2, 3)
		Expect(driver.LastStored(ctx, framerSvc, key)).To(Equal(22 * telem.SecondTS))
	})

	It("Should return the latest time of several channels", func(ctx SpecContext) {
		empty := create(ctx)
		write(ctx, 1, 2, 3)
		Expect(driver.LastStored(ctx, framerSvc, empty, key)).
			To(Equal(3 * telem.SecondTS))
	})

	It("Should return zero for a channel with no data", func(ctx SpecContext) {
		Expect(driver.LastStored(ctx, framerSvc, key)).To(Equal(telem.TimeStamp(0)))
	})

	It("Should return the last timestamp of the last write", func(ctx SpecContext) {
		write(ctx, 1, 2, 3)
		write(ctx, 20, 21, 22)
		Expect(driver.LastStored(ctx, framerSvc, key)).
			To(Equal(22 * telem.SecondTS))
	})
})
