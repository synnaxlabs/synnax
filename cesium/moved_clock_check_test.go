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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a channel that moves to another clock during a read", func() {
	const (
		oldClock = cesium.ChannelKey(1)
		newClock = cesium.ChannelKey(2)
		data     = cesium.ChannelKey(3)
	)
	DescribeTable("Should give each frame one state of the channel and its new clock",
		func(ctx SpecContext, moved, backward bool) {
			db := mustOpenDBOnFS(ctx, xfs.NewMem(), cesium.WithPointerLog())
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{
					Key:      oldClock,
					Name:     "old",
					IsIndex:  true,
					DataType: telem.TimestampT,
				},
				cesium.Channel{
					Key:      newClock,
					Name:     "new",
					IsIndex:  true,
					DataType: telem.TimestampT,
				},
				cesium.Channel{
					Key: data, Name: "data", Index: newClock, DataType: telem.Int64T,
				},
			)).To(Succeed())
			open := func(start telem.TimeStamp, clock cesium.ChannelKey) *cesium.Writer {
				GinkgoHelper()
				return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: []cesium.ChannelKey{clock, data},
					Clock:    clock,
					Start:    start * telem.SecondTS,
				}))
			}
			commit := func(w *cesium.Writer, clock cesium.ChannelKey, at int64) error {
				if _, _, err := w.Write(ctx, telem.MultiFrame(
					[]cesium.ChannelKey{clock, data},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(telem.TimeStamp(at)),
						telem.NewSeriesV(at),
					},
				), nil); err != nil {
					return err
				}
				_, _, err := w.Commit(ctx, nil)
				return err
			}
			first := oldClock
			if !moved {
				first = newClock
			}
			w := open(10, first)
			Expect(commit(w, first, 10)).To(Succeed())
			Expect(w.Close(ctx)).To(Succeed())
			iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Channels: []cesium.ChannelKey{data, newClock},
				Bounds:   (11 * telem.SecondTS).Range(telem.TimeStampMax),
			}))
			w = open(20, newClock)
			at := int64(20)
			Expect(commit(w, newClock, at)).To(Succeed())
			stop, done := make(chan struct{}), make(chan error, 1)
			go func() {
				for {
					select {
					case <-stop:
						done <- nil
						return
					default:
					}
					at++
					if err := commit(w, newClock, at); err != nil {
						done <- err
						return
					}
				}
			}()
			torn, frames := 0, 0
			for end := time.Now().Add(2 * time.Second); time.Now().Before(end); {
				if backward {
					Expect(iter.SeekLast(ctx)).To(BeTrue())
					Expect(iter.Prev(ctx, telem.TimeSpanMax)).To(BeTrue())
				} else {
					Expect(iter.SeekFirst(ctx)).To(BeTrue())
					Expect(iter.Next(ctx, telem.TimeSpanMax)).To(BeTrue())
				}
				frames++
				if fr := iter.Value(); fr.Get(data).Len() != fr.Get(newClock).Len() {
					torn++
				}
			}
			close(stop)
			Eventually(done).Should(Receive(Succeed()))
			Expect(w.Close(ctx)).To(Succeed())
			Expect(iter.Close()).To(Succeed())
			Expect(frames).To(BeNumerically(">", 10))
			Expect(torn).To(BeZero(), "of %d frames", frames)
		},
		Entry("when it was on that clock at the open", false, false),
		Entry("when it moved after the open", true, false),
		Entry("when it moved after the open, read backward", true, true),
	)
})
