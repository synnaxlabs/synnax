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
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("SyncDue", func() {
	It("Should make a segment that an auto commit seals durable before the persist "+
		"interval passes", func(ctx SpecContext) {
		fsys := MustSucceed(fault.New(fault.Config{}))
		db := openTestDB(ctx, fsys, true, cesium.WithFileSizeCap(64))
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
		)).To(Succeed())
		keys := channel.Keys{channel.Key(idx), channel.Key(data)}
		w := DeferClose(MustSucceed(db.svc.Open(ctx, writer.Config{
			ControlSubject:           control.Subject{Key: "auto", Name: "auto"},
			Keys:                     keys,
			Start:                    10 * telem.SecondTS,
			Authorities:              []control.Authority{1},
			EnableAutoCommit:         new(true),
			AutoIndexPersistInterval: telem.Hour,
		})))
		Expect(w.Write(frame.NewMulti(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14, 15, 16, 17, 18, 19),
			telem.NewSeriesV[int64](1, 2, 3, 4, 5, 6, 7, 8, 9, 10),
		}))).To(BeTrue())
		// The session syncs at most once an hour, so only the wake of SyncDue makes
		// the sealed segment durable.
		stored := func(ctx context.Context) int64 {
			GinkgoHelper()
			image := MustSucceed(fsys.Crash(fault.CrashConfig{}))
			reopened := mustOpenLogDBOnFS(ctx, image)
			return MustSucceed(reopened.Read(ctx, telem.TimeRangeMax, data)).
				Get(data).Len()
		}
		Eventually(stored).WithContext(ctx).Should(BeEquivalentTo(10))
	})
})
