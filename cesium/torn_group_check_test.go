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
	"strconv"
	"strings"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a read beside the commit of a clock and its data", func() {
	for fsName, makeFS := range FileSystems {
		Context("FS: "+fsName, func() {
			It("Should show the stamps of the commit only with its samples",
				func(ctx SpecContext) {
					g := &commitGate{
						entered: make(chan struct{}),
						release: make(chan struct{}),
					}
					// With the cap, each commit switches files, so it writes a file
					// that the gate can hold.
					db := mustOpenDBOnFS(
						ctx,
						&commitGateFS{FS: makeFS(), g: g},
						cesium.WithFileSizeCap(8*telem.Byte),
					)
					index, data := GenerateChannelKey(), GenerateChannelKey()
					createWithIndex(ctx, db, index, data, telem.Int64T)
					keys := []cesium.ChannelKey{index, data}
					w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Channels: keys,
						Clock:    index,
						Start:    10 * telem.SecondTS,
					}))
					MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
						telem.NewSeriesSecondsTSV(10, 11, 12),
						telem.NewSeriesV[int64](1, 2, 3),
					}), nil))
					var once sync.Once
					open := func() {
						once.Do(func() {
							g.mu.Lock()
							g.armed = false
							g.mu.Unlock()
							close(g.release)
						})
					}
					DeferCleanup(open)
					g.mu.Lock()
					g.prefix, g.armed = strconv.Itoa(int(data))+"/", true
					g.mu.Unlock()
					done := make(chan error, 1)
					go func() {
						_, _, err := w.Commit(ctx, nil)
						done <- err
					}()
					By("Holding the commit in a write of its data channel")
					Eventually(g.entered).Should(BeClosed())
					g.mu.Lock()
					clockFirst := false
					for _, name := range g.writes {
						clockFirst = clockFirst ||
							strings.HasPrefix(name, strconv.Itoa(int(index))+"/")
					}
					g.mu.Unlock()
					Expect(clockFirst).To(
						BeTrue(),
						"the commit wrote its data before its clock",
					)
					fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, index, data))
					stamps, samples := fr.Get(index).Len(), fr.Get(data).Len()
					Expect(stamps).To(
						Equal(samples),
						"a read saw %d stamps of the commit and %d of its samples",
						stamps,
						samples,
					)
					open()
					Eventually(done).Should(Receive(Succeed()))
					Expect(w.Close(ctx)).To(Succeed())
					fr = MustSucceed(db.Read(ctx, telem.TimeRangeMax, index, data))
					Expect(fr.Get(index).Len()).To(BeEquivalentTo(3))
					Expect(fr.Get(data).Len()).To(BeEquivalentTo(3))
				},
			)
		})
	}
})
