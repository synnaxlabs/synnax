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
	"strconv"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/control"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	xtime "github.com/synnaxlabs/x/time"
)

var _ = Describe(
	"Check: the stream of a chain of handoffs during a held write",
	func() {
		It("Should stream each sample that storage holds of a channel that its writer "+
			"lost while it waited for an older write", func(ctx SpecContext) {
			x, y := channel.NewKey(1, 1), channel.NewKey(1, 2)
			hold := &heldWrite{
				dir:     strconv.FormatUint(uint64(cesium.ChannelKey(y)), 10),
				held:    make(chan struct{}),
				release: make(chan struct{}),
			}
			DeferCleanup(hold.Free)
			db := MustOpenContext(cesium.Open(
				ctx,
				"",
				cesium.WithFS(heldWriteFS{FS: xfs.NewMem(), hold: hold}),
				cesium.WithClockKeys(newClockKeys),
			))
			DeferCleanup(StartRun(db.Run))
			db.SetRecordedClocks(nil)
			writes := confluence.NewStream[relay.Response](10)
			svc := MustSucceed(writer.NewService(writer.ServiceConfig{
				TS:           db,
				Writes:       writes,
				RelayStopped: make(chan struct{}),
				Clock:        xtime.Real,
			}))
			tdb := &testDB{DB: db}
			Expect(
				tdb.CreateChannel(ctx, storedChannel(x), storedChannel(y)),
			).To(Succeed())
			svc.SetChannelResolver(tdb)
			open := func(
				name string,
				keys channel.Keys,
				authority control.Authority,
				start telem.TimeStamp,
			) *writer.Writer {
				GinkgoHelper()
				groups := make([]channel.Keys, len(keys))
				for i, key := range keys {
					groups[i] = channel.Keys{key}
				}
				return MustSucceed(svc.Open(ctx, writer.Config{
					ControlSubject: control.Subject{Key: name, Name: name},
					Keys:           keys,
					TimeGroups:     groups,
					Start:          start,
					Authorities:    []control.Authority{authority},
					Sync:           new(true),
				}))
			}
			type result struct {
				authorized bool
				err        error
			}
			write := func(w *writer.Writer, fr frame.Frame) chan result {
				wrote := make(chan result, 1)
				go func() {
					defer GinkgoRecover()
					authorized, err := w.Write(fr)
					wrote <- result{authorized: authorized, err: err}
				}()
				return wrote
			}
			// stored returns the samples of x that storage holds. The value of each is
			// its
			// second.
			stored := func() []int64 {
				GinkgoHelper()
				return tdb.values(ctx, telem.TimeRangeMax, cesium.ChannelKey(x))
			}
			// z writes y, and Cesium holds the write.
			z := open("z", channel.Keys{y}, 100, 10*telem.SecondTS)
			hold.armed.Store(true)
			zWrote := write(z, clockedFrame(z, channel.Keys{y}, 10))
			Eventually(ctx, hold.held).Should(BeClosed())
			// a takes y from z. An open that waits for the held write of z is correct,
			// so the spec gives the open only a short time while Cesium holds z.
			opened := make(chan *writer.Writer, 1)
			go func() {
				defer GinkgoRecover()
				opened <- open("a", channel.Keys{x, y}, 150, 11*telem.SecondTS)
			}()
			var a *writer.Writer
			select {
			case a = <-opened:
			case <-time.After(500 * time.Millisecond):
			}
			held := a != nil
			if !held {
				hold.Free()
				Eventually(ctx, opened).Should(Receive(&a))
			}
			// a writes and commits x, and waits for z before it writes y.
			aWrote := write(a, clockedFrame(a, channel.Keys{x, y}, 11))
			Eventually(ctx, stored).Should(Equal([]int64{11}))
			// c takes x from a, and writes it. No write of the chain waits for a later
			// one, so the order z, a, c holds every write whole.
			c := open("c", channel.Keys{x}, 250, 12*telem.SecondTS)
			cWrote := write(c, clockedFrame(c, channel.Keys{x}, 12))
			if held {
				Consistently(aWrote).ShouldNot(Receive(), "a did not wait for z")
			}
			hold.Free()
			var zRes, aRes, cRes result
			Eventually(ctx, zWrote).Should(Receive(&zRes))
			Eventually(ctx, aWrote).Should(Receive(&aRes))
			Eventually(ctx, cWrote).Should(Receive(&cRes))
			Expect([]error{zRes.err, aRes.err, cRes.err}).To(HaveEach(Succeed()))
			Expect(z.Close()).To(Succeed())
			Expect(a.Close()).To(Succeed())
			Expect(c.Close()).To(Succeed())
			streamed := make([]int64, 0, 2)
			for len(writes.Outlet()) > 0 {
				var res relay.Response
				Expect(writes.Outlet()).To(Receive(&res))
				for key, s := range res.Frame.Entries() {
					if key != x {
						continue
					}
					streamed = append(streamed, s.Unmarshal[int64]()...)
				}
			}
			Expect(stored()).To(Equal([]int64{11, 12}))
			Expect(streamed).To(
				Equal(stored()),
				"the stream of x holds other samples than storage",
			)
			Expect(aRes.authorized).To(
				BeTrue(),
				"the write of a reported a refusal, and storage holds its sample of x",
			)
		}, SpecTimeout(20*time.Second))
	},
)
