// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("One Cesium claim per key", func() {
	It(
		"Should stream two channels and their clock with one alignment while a "+
			"session of lower authority holds one of them",
		func(ctx SpecContext) {
			r := newTestRelay(10)
			db := mustOpenRelayDB(ctx, r)
			a := channel.Key(db.createStored(ctx, telem.Int64T))
			b := channel.Key(db.createStored(ctx, telem.Int64T))
			open := func(
				name string,
				auth control.Authority,
				keys ...channel.Key,
			) *writer.Writer {
				GinkgoHelper()
				return DeferClose(
					MustSucceed(db.svc.Open(ctx, controlConfig(name, auth, keys...))),
				)
			}
			open("one", 1, b)
			both := open("both", 2, a, b)
			Expect(both.Clocks()[a]).To(Equal(both.Clocks()[b]))
			Expect(
				both.Write(clockedFrame(both, channel.Keys{a, b}, 10, 11, 12)),
			).To(BeTrue())
			var res relay.Response
			Eventually(r.Outlet()).Should(Receive(&res))
			first := res.Frame.Get(both.Clocks()[a]).Series[0].Alignment
			Expect(res.Frame.Get(a).Series[0].Alignment).To(Equal(first))
			Expect(res.Frame.Get(b).Series[0].Alignment).To(Equal(first))
			end, authorized := MustSucceed2(both.Commit())
			Expect(authorized).To(BeTrue())
			Expect(end).To(Equal(12*telem.SecondTS + 1))
			fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, uint32(b)))
			Expect(fr.Get(uint32(b)).Series).
				To(ConsistOf(MatchSeriesDataV[int64](10, 11, 12)))
		},
	)
})
