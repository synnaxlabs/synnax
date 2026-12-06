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
			db := openDBOnFS(ctx, createImageFS{FS: disk, m: m})
			stop := GoRun(ctx, db.Run)
			// Fixed keys keep each image the same from run to run.
			keys := []cesium.ChannelKey{1, 2}
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{
					Key:      keys[0],
					IsIndex:  true,
					DataType: telem.TimestampT,
				},
				cesium.Channel{
					Key:      keys[1],
					Index:    keys[0],
					DataType: telem.Int64T,
				},
			)).To(Succeed())
			m.armed.Store(true)
			m.take("return of CreateChannel")
			for i := range 3 {
				first := telem.TimeStamp(10*i + 1)
				Expect(commitFrame(ctx, db, first*telem.SecondTS, telem.MultiFrame(
					keys,
					[]telem.Series{
						telem.NewSeriesSecondsTSV(first, first+1),
						telem.NewSeriesV[int64](1, 2),
					},
				))).To(Succeed())
				m.take(fmt.Sprintf("return of write %d", i+1))
			}
			Expect(stop()).To(Succeed())
			Expect(db.Close()).To(Succeed())
			Expect(m.err).ToNot(HaveOccurred())
			Expect(m.images).ToNot(BeEmpty())
			for _, img := range m.images {
				// An Open may refuse a damaged image. It must return.
				opened := make(chan error, 1)
				go func() {
					imageDB, err := cesium.Open(
						context.WithoutCancel(ctx),
						"",
						cesium.WithFS(img.disk),
					)
					if err == nil {
						err = imageDB.Close()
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
