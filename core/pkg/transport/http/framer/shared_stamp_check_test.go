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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	svcframer "github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the lines of a read of channels that share stamps", func() {
	DescribeTable("Should count a stamp that two channels share as one line",
		func(ctx SpecContext, latest, earliest uint32, want []string) {
			channels := append(
				createChannels(ctx, telem.Float32T),
				createChannels(ctx, telem.Float32T)...,
			)
			for i := range channels {
				writeSeconds(ctx, channels[i:i+1], 10, 20, 30)
			}
			res := response(
				channels,
				svcframer.IteratorConfig{ChunkSize: int64(max(latest, earliest))},
			)
			res.Latest, res.Earliest = latest, earliest
			Expect(csvRows(MustSucceed(encode(ctx, csvEncoder, res)))).To(Equal(want))
		},
		Entry(
			"in a latest read",
			uint32(2),
			uint32(0),
			[]string{"20000000000,20,20", "30000000000,30,30"},
		),
		Entry(
			"in an earliest read",
			uint32(0),
			uint32(2),
			[]string{"10000000000,10,10", "20000000000,20,20"},
		),
	)
})
