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
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a time_of writer behind a source that changed hands", func() {
	It("Should store a sample after the first writer of the source came back", func(
		ctx SpecContext,
	) {
		db := openTestDB(ctx, xfs.NewMem())
		data := db.createStored(ctx, telem.Int64T)
		derived := db.createStored(ctx, telem.Int64T)
		second := func(s ...int64) []telem.TimeStamp {
			out := make([]telem.TimeStamp, len(s))
			for i, v := range s {
				out[i] = telem.TimeStamp(v) * telem.SecondTS
			}
			return out
		}
		open := func(
			subject string,
			auth control.Authority,
			key, source cesium.ChannelKey,
			start int64,
		) *writer.Writer {
			GinkgoHelper()
			cfg := controlConfig(subject, auth, channel.Key(key))
			cfg.Start = second(start)[0]
			cfg.TimeOf = channel.Key(source)
			cfg.EnableAutoCommit = new(true)
			return MustSucceed(db.svc.Open(ctx, cfg))
		}
		write := func(w *writer.Writer, key cesium.ChannelKey, times ...int64) {
			GinkgoHelper()
			Expect(w.Write(framesAt(w, second(times...), 0, key))).To(BeTrue())
		}
		first := open("first", 200, data, 0, 10)
		write(first, data, 10)
		live := open("live", 250, data, 0, 20)
		write(live, data, 20)
		Expect(live.Close()).To(Succeed())
		write(first, data, 30)

		w := open("before", 200, derived, data, 10)
		write(w, derived, 10, 20)
		Expect(w.Close()).To(Succeed())
		w = open("after", 200, derived, data, 30)
		write(w, derived, 30)
		Expect(w.Close()).To(Succeed())
		Expect(first.Close()).To(Succeed())
		Expect(db.stamps(ctx, derived)).To(Equal(second(10, 20, 30)))
	})
})
