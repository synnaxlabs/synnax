// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	. "github.com/synnaxlabs/synnax/pkg/service/framer/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("OpenServices", func() {
	It("Should open services that store a calculation on its input", func(
		ctx SpecContext,
	) {
		node := testutil.NewNode(ctx)
		svcs := OpenServices(ctx, node)
		Expect(svcs.Status).ToNot(BeNil())
		Expect(svcs.ChannelGraph).ToNot(BeNil())
		input := channel.Channel{
			Name:     channeltestutil.UniqueChannelName(),
			DataType: telem.Float64T,
			Virtual:  true,
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svcs.Channel.NewWriter(tx).Create(ctx, &input)
		})).To(Succeed())
		creator := calctestutil.Creator{
			DB:          node.DB,
			Channel:     svcs.Channel,
			Calculation: svcs.Calculation,
		}
		out := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Name:       channeltestutil.UniqueChannelName(),
			Expression: "return " + input.Name,
		}))
		calc := MustSucceed(creator.CalculationOf(ctx, out.Key()))
		Expect(calc.Expression).To(Equal("return " + input.Name))
		Expect(MustSucceed(svcs.ChannelGraph.Failed(ctx, out.Key()))).To(BeFalse())
	})
})
