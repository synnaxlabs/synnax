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
	"context"
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// openWait is how long an Open on a crash image of a few small channels may take.
const openWait = 10 * time.Second

var _ = Describe("Open after a crash", func() {
	It("Should return from each Open on a crash image of creates and writes",
		func(ctx SpecContext) {
			disk := MustSucceed(fault.New(fault.Config{}))
			m := &createImager{disk: disk}
			// The spec holds every image at once, so small log files keep them small.
			small := []cesium.Option{
				cesium.WithLogDeleteReserve(log.MinDeleteReserve),
				cesium.WithLogFileSize(8 * log.MinDeleteReserve),
			}
			db := openDBOnFS(ctx, stepFS{FS: disk, m: m}, small...)
			stop := GoRun(ctx, db.Run)
			// Fixed keys keep each image the same from run to run.
			keys := []cesium.ChannelKey{1, 2}
			chs := []testutil.Channel{
				{Key: keys[0], IsIndex: true, DataType: telem.TimestampT},
				{Key: keys[1], Index: keys[0], DataType: telem.Int64T},
			}
			m.armed.Store(true)
			m.take("start of the writes")
			for i := range 3 {
				first := telem.TimeStamp(10*i + 1)
				Expect(commitFrame(ctx, db, first*telem.SecondTS, telem.MultiFrame(
					keys,
					[]telem.Series{
						telem.NewSeriesSecondsTSV(first, first+1),
						telem.NewSeriesV[int64](1, 2),
					},
				), chs...)).To(Succeed())
				m.take(fmt.Sprintf("return of write %d", i+1))
			}
			Expect(stop()).To(Succeed())
			Expect(db.Close(ctx)).To(Succeed())
			Expect(m.err).ToNot(HaveOccurred())
			Expect(m.images).ToNot(BeEmpty())
			for _, img := range m.images {
				// An Open may refuse a damaged image. It must return.
				opened := make(chan error, 1)
				go func() {
					imageDB, err := cesium.Open(
						context.WithoutCancel(ctx),
						"",
						append([]cesium.Option{cesium.WithFS(img.disk)}, small...)...,
					)
					if err == nil {
						err = imageDB.Close(ctx)
					}
					opened <- err
				}()
				Eventually(opened).WithTimeout(openWait).Should(
					Receive(),
					"the Open did not return after a crash at the %s",
					img.step,
				)
			}
		})
})
