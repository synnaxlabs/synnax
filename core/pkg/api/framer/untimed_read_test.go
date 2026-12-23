// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package framer_test

import (
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apiframer "github.com/synnaxlabs/synnax/pkg/api/framer"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Untimed read keys", func() {
	create := func(ctx SpecContext) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{Name: UniqueChannelName(), DataType: telem.Float32T}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Channel.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}

	It("Should fail a read that marks untimed a key it does not request", func(
		ctx SpecContext,
	) {
		data, other := create(ctx), create(ctx)
		Expect(apiSvc.Read(rootCtx(ctx), apiframer.ReadRequest{
			Keys:        channel.Keys{data.Key()},
			UntimedKeys: channel.Keys{other.Key()},
			TimeRanges:  []telem.TimeRange{telem.TimeRangeMax},
		})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				fmt.Sprintf("untimed_keys: channel %d is not requested", other.Key()),
			)),
		))
	})

	It("Should give back the keys that the request marks untimed", func(
		ctx SpecContext,
	) {
		data, other := create(ctx), create(ctx)
		res := MustSucceed(apiSvc.Read(rootCtx(ctx), apiframer.ReadRequest{
			Keys:        channel.Keys{data.Key(), other.Key()},
			UntimedKeys: channel.Keys{other.Key()},
			TimeRanges:  []telem.TimeRange{telem.TimeRangeMax},
		}))
		Expect(res.UntimedKeys).To(Equal(channel.Keys{other.Key()}))
	})
})
