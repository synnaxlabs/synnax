// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Written", func() {
	var (
		db       *gorp.DB
		channels *channel.Service
		svc      *calculation.Service
	)
	BeforeEach(func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		db = node.DB
		channels = openChannels(ctx, node)
		svc = MustOpen(calculation.OpenService(ctx, calculation.ServiceConfig{
			DB:      db,
			Channel: channels,
			Framer:  node.Framer,
		}))
	})
	virtual := func() channel.Channel {
		return channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Int64T,
			Virtual:  true,
		}
	}
	// createOutput creates, in tx, a calculation of expression and the channel it
	// writes.
	createOutput := func(
		ctx SpecContext,
		tx gorp.Tx,
		expression string,
	) (calculation.Calculation, channel.Channel) {
		GinkgoHelper()
		c := calculation.Calculation{Expression: expression}
		out := MustSucceed(svc.NewWriter(tx).CreateOutput(ctx, &c, virtual()))
		return c, out[0]
	}

	It("Should return each channel that a calculation writes", func(ctx SpecContext) {
		input := virtual()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channels.NewWriter(tx).Create(ctx, &input)
		})).To(Succeed())
		var first, second channel.Channel
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, first = createOutput(ctx, tx, "return 1")
			_, second = createOutput(ctx, tx, "return "+input.Name)
			return nil
		})).To(Succeed())
		Expect(svc.Written(ctx, db)).To(ConsistOf(first.Key(), second.Key()))
	})

	It("Should see an output staged in the same transaction", func(ctx SpecContext) {
		tx := DeferClose(db.OpenTx())
		_, staged := createOutput(ctx, tx, "return 1")
		Expect(svc.Written(ctx, tx)).To(ConsistOf(staged.Key()))
		Expect(svc.Written(ctx, db)).To(BeEmpty())
	})

	It("Should drop the output of a deleted calculation", func(ctx SpecContext) {
		var kept, deleted calculation.Calculation
		var keptOutput channel.Channel
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			kept, keptOutput = createOutput(ctx, tx, "return 1")
			deleted, _ = createOutput(ctx, tx, "return 2")
			return nil
		})).To(Succeed())
		Expect(kept.Key).ToNot(Equal(deleted.Key))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Delete(ctx, deleted.Key)
		})).To(Succeed())
		Expect(svc.Written(ctx, db)).To(ConsistOf(keptOutput.Key()))
	})
})
