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
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("MatchCalculated", func() {
	var (
		node    testutil.Node
		a, b    channel.Channel
		outputs channel.Keys
		// read is the snapshot that the last call to Outputs read through.
		read gorp.Snapshot
	)
	BeforeEach(func(ctx SpecContext) {
		node = testutil.NewNode(ctx)
		outputs = nil
		read = nil
	})
	open := func(ctx SpecContext, cfgs ...channel.ServiceConfig) *channel.Service {
		GinkgoHelper()
		svc := openService(ctx, node, cfgs...)
		chs := []channel.Channel{
			{Handle: "a", DataType: telem.Float32T, Virtual: true},
			{Handle: "b", DataType: telem.Float32T, Virtual: true},
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).CreateMany(ctx, &chs)
		})).To(Succeed())
		a, b = chs[0], chs[1]
		return svc
	}
	withOutputs := channel.ServiceConfig{
		Outputs: func(_ context.Context, snap gorp.Snapshot) (channel.Keys, error) {
			read = snap
			return outputs, nil
		},
	}
	matched := func(
		ctx SpecContext,
		svc *channel.Service,
		snap gorp.Snapshot,
		calculated bool,
	) []string {
		GinkgoHelper()
		var res []channel.Channel
		Expect(svc.NewRetrieve().
			Where(channel.MatchCalculated(calculated)).
			Where(channel.MatchKeys(a.Key(), b.Key())).
			Entries(&res).
			Exec(ctx, snap)).To(Succeed())
		names := make([]string, len(res))
		for i, ch := range res {
			names[i] = ch.Handle
		}
		return names
	}

	It("Should match the channels that Outputs returns", func(ctx SpecContext) {
		svc := open(ctx, withOutputs)
		outputs = channel.Keys{a.Key()}
		Expect(matched(ctx, svc, node.DB, true)).To(ConsistOf("a"))
		Expect(matched(ctx, svc, node.DB, false)).To(ConsistOf("b"))
	})

	It("Should pass Outputs the snapshot that the query reads", func(ctx SpecContext) {
		svc := open(ctx, withOutputs)
		tx := DeferClose(node.DB.OpenTx())
		Expect(matched(ctx, svc, tx, true)).To(BeEmpty())
		Expect(read).To(BeIdenticalTo(gorp.Snapshot(tx)))
	})

	It("Should refuse an edit of the data type of a calculated channel", func(
		ctx SpecContext,
	) {
		svc := open(ctx, withOutputs)
		outputs = channel.Keys{a.Key()}
		setType := func(key channel.Key) error {
			return node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.NewWriter(tx).Apply(ctx, key, channel.NewSetAction(
					channel.SetPayload{Path: []string{"data_type"}, Value: "float64"},
				))
				return err
			})
		}
		Expect(setType(a.Key())).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("which its calculation sets")),
		))
		Expect(setType(b.Key())).To(Succeed())
		var res []channel.Channel
		Expect(svc.NewRetrieve().
			Where(channel.MatchKeys(a.Key(), b.Key())).
			Entries(&res).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(res).To(ConsistOf(
			SatisfyAll(HaveField("Handle", "a"), HaveField("DataType", telem.Float32T)),
			SatisfyAll(HaveField("Handle", "b"), HaveField("DataType", telem.Float64T)),
		))
	})

	DescribeTable("Should fail a query on a service with no Outputs", func(
		ctx SpecContext,
		calculated bool,
	) {
		svc := open(ctx)
		var res []channel.Channel
		Expect(svc.NewRetrieve().
			Where(channel.MatchCalculated(calculated)).
			Entries(&res).
			Exec(ctx, node.DB)).
			To(MatchError(ContainSubstring("no source of calculation outputs")))
	},
		Entry("calculated", true),
		Entry("not calculated", false),
	)
})
