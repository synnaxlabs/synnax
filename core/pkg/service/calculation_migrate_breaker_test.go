// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Calculation records upgrade breaker", func() {
	It("Should open a v0.62 store whose calculation resets on a key never issued", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		keys := MustSucceed(n.Channel.Allocate(ctx, []distchannel.Channel{
			{Name: "windowed", RawKey: distchannel.FreeKey, Virtual: true},
		}))
		// v0.62 checks no reset channel on a create or a dispatch, so a client can
		// store a key that the Core never issued.
		unissued := distchannel.NewKey(node.KeyFree, keys[0].Key().LocalKey()+100)
		windowed := channelv1.Channel{
			Name:        keys[0].Name,
			Leaseholder: node.KeyFree,
			LocalKey:    keys[0].Key().LocalKey(),
			DataType:    telem.Float32T,
			Virtual:     true,
			Expression:  "return 3",
			Operations: []channelv1.Operation{
				{Type: channelv1.OperationTypeMax, ResetChannel: unissued},
			},
		}
		Expect(gorp.WrapWriter[channelv1.Key, *channelv1.Channel](n.DB).
			Set(ctx, &windowed)).To(Succeed())

		l := MustOpenContext(layer.Open(ctx, n))

		var c calculation.Calculation
		Expect(l.Calculation.NewRetrieve().
			Where(calculation.MatchOutputs(windowed.Key())).
			Entry(&c).
			Exec(ctx, n.DB)).To(Succeed())
		Expect(c.Expression).To(Equal("return 3"))
	})

	It(
		"Should open a v0.62 store whose calculation holds an operation of no type",
		func(
			ctx SpecContext,
		) {
			n := testutil.NewNode(ctx)
			keys := MustSucceed(n.Channel.Allocate(ctx, []distchannel.Channel{
				{Name: "untyped", RawKey: distchannel.FreeKey, Virtual: true},
			}))
			// The legacy decode of channel v0 leaves the type empty when a stored
			// operation has none, and no chain step checks it.
			untyped := channelv1.Channel{
				Name:        keys[0].Name,
				Leaseholder: node.KeyFree,
				LocalKey:    keys[0].Key().LocalKey(),
				DataType:    telem.Float32T,
				Virtual:     true,
				Expression:  "return 3",
				Operations:  []channelv1.Operation{{Duration: telem.Second}},
			}
			Expect(gorp.WrapWriter[channelv1.Key, *channelv1.Channel](n.DB).
				Set(ctx, &untyped)).To(Succeed())

			l := MustOpenContext(layer.Open(ctx, n))

			var c calculation.Calculation
			Expect(l.Calculation.NewRetrieve().
				Where(calculation.MatchOutputs(untyped.Key())).
				Entry(&c).
				Exec(ctx, n.DB)).To(Succeed())
			Expect(c.Validate()).To(Succeed())
		},
	)
})
