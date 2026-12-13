// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium_test

import (
	"os"
	"path"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

var _ = Describe("Check: a stored channel whose channel file fails its check", func() {
	It("Should read as a channel with invalid metadata, not as one that does not "+
		"exist", func(ctx SpecContext) {
		fs := MustSucceed(fault.New(fault.Config{}))
		idx, data := cesium.ChannelKey(1), cesium.ChannelKey(2)
		keys := []cesium.ChannelKey{idx, data}
		var (
			mu       sync.Mutex
			reported []error
		)
		open := func(clock *timetestutil.Clock) *cesium.DB {
			GinkgoHelper()
			return MustSucceed(cesium.Open(
				ctx,
				"",
				cesium.WithFS(fs),
				cesium.WithPointerLog(),
				cesium.WithClock(clock),
				cesium.WithErrorHandler(func(err error) {
					mu.Lock()
					defer mu.Unlock()
					reported = append(reported, err)
				}),
			))
		}
		clock := timetestutil.NewClock(time.Unix(1_000_000, 0))
		db := open(clock)
		stop := StartRun(db.Run)
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: data, Index: idx, DataType: telem.Float64T},
		)).To(Succeed())
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    idx,
			Start:    10 * telem.SecondTS,
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(10, 11, 12),
			telem.NewSeriesV(1.0, 2.0, 3.0),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close()).To(Succeed())
		// A switch puts the segments of both keys in a head.
		Eventually(clock.Pending).Should(BeNumerically(">", 0))
		clock.Advance(25 * time.Hour)
		Eventually(func() error {
			_, _, err := checkpoint.Read(fs, 2)
			return err
		}).Should(Succeed())
		stop()
		Expect(db.Close()).To(Succeed())

		name := path.Join(channelKeyToPath(data), "channel")
		f := MustSucceed(fs.Open(name, os.O_RDWR))
		info := MustSucceed(f.Stat())
		b := make([]byte, 1)
		MustSucceed(f.ReadAt(b, info.Size()-1))
		b[0] ^= 1
		MustSucceed(f.WriteAt(b, info.Size()-1))
		Expect(f.Sync()).To(Succeed())
		Expect(f.Close()).To(Succeed())

		db = open(timetestutil.NewClock(time.Unix(2_000_000, 0)))
		DeferCleanup(func() { Expect(db.Close()).To(Succeed()) })
		mu.Lock()
		Expect(reported).To(
			ContainElement(MatchError(cesium.ErrMetaInvalid)),
			"the error of the skipped directory",
		)
		mu.Unlock()
		Expect(MustSucceed(db.RetrieveChannel(ctx, idx)).Key).To(Equal(idx))
		Expect(db.RetrieveChannel(ctx, data)).Error().To(SatisfyAll(
			Not(MatchError(cesium.ErrChannelNotFound)),
			MatchError(cesium.ErrMetaInvalid),
			MatchError(place.ErrCorrupt),
		))
	})
})
