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
	"bytes"
	"sync/atomic"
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
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	xtime "github.com/synnaxlabs/x/time"
)

// handoffInlet runs handoff at the first call of Inlet after armed turns true, before
// it returns the inlet of the stream.
type handoffInlet struct {
	*confluence.Stream[relay.Response]
	handoff func()
	armed   atomic.Bool
}

func (h *handoffInlet) Inlet() chan<- relay.Response {
	if h.armed.CompareAndSwap(true, false) {
		h.handoff()
	}
	return h.Stream.Inlet()
}

var _ = Describe("Check: the stream order of a control handoff", func() {
	var (
		virtual = channel.NewKey(1, 1)
		stored  = channel.NewKey(1, 2)
	)
	// open returns a writer service on a Cesium DB in memory, and the inlet that its
	// writers send their writes to. virtual is a leased virtual channel, and stored is
	// a stored channel.
	open := func(ctx SpecContext) (*writer.Service, *handoffInlet) {
		GinkgoHelper()
		db := MustOpenContext(cesium.Open(
			ctx,
			"",
			cesium.WithFS(xfs.NewMem()),
			cesium.WithLogFileSize(logFileSize),
			cesium.WithClockKeys(newClockKeys),
		))
		DeferCleanup(StartRun(db.Run))
		db.SetRecordedClocks(nil)
		writes := &handoffInlet{Stream: confluence.NewStream[relay.Response](10)}
		svc := MustSucceed(writer.NewService(writer.ServiceConfig{
			TS:           db,
			Writes:       writes,
			RelayStopped: make(chan struct{}),
			Clock:        xtime.Real,
		}))
		tdb := &testDB{DB: db}
		Expect(tdb.CreateChannel(
			ctx,
			storedChannel(stored),
			virtualChannel(cesium.ChannelKey(virtual)),
		)).To(Succeed())
		svc.SetChannelResolver(tdb)
		return svc, writes
	}
	config := func(
		name string,
		key channel.Key,
		authority control.Authority,
	) writer.Config {
		return writer.Config{
			ControlSubject: control.Subject{Key: name, Name: name},
			Keys:           channel.Keys{key},
			Start:          10 * telem.SecondTS,
			Authorities:    []control.Authority{authority},
			Sync:           new(true),
		}
	}
	// sampleAt returns a frame for w that holds one sample of key at second, whose
	// value
	// is the second.
	sampleAt := func(
		w *writer.Writer,
		key channel.Key,
		second telem.TimeStamp,
	) frame.Frame {
		GinkgoHelper()
		if key == virtual {
			return frame.NewUnary(key, telem.NewSeriesV(int64(second)))
		}
		return clockedFrame(w, channel.Keys{key}, second)
	}
	// streamed returns the writer of each frame of key in writes, in order: low for the
	// frames that hold the value low, and high for the rest.
	streamed := func(writes *handoffInlet, key channel.Key, low int64) []string {
		GinkgoHelper()
		var order []string
		for len(writes.Outlet()) > 0 {
			var res relay.Response
			Expect(writes.Outlet()).To(Receive(&res))
			if bytes.Equal(DataOf(res.Frame.Get(key)), telem.NewSeriesV(low).Data) {
				order = append(order, "low")
			} else {
				order = append(order, "high")
			}
		}
		return order
	}

	DescribeTable("Should stream no write of a writer that lost control after a "+
		"write of the writer that took it", func(
		ctx SpecContext,
		key channel.Key,
	) {
		svc, writes := open(ctx)
		low := MustSucceed(svc.Open(ctx, config("low", key, 100)))
		type opened struct {
			w   *writer.Writer
			err error
		}
		highs := make(chan opened, 1)
		// The handoff runs after the gate of low lets its write through, as low sends
		// it to the relay. It waits up to a second for high to write. A writer that
		// keeps its gate across the send holds high back until low sends.
		writes.handoff = func() {
			go func() {
				w, err := svc.Open(ctx, config("high", key, 200))
				if err == nil {
					_, err = w.Write(sampleAt(w, key, 12))
				}
				highs <- opened{w: w, err: err}
			}()
			select {
			case o := <-highs:
				highs <- o
			case <-time.After(time.Second):
			}
		}
		writes.armed.Store(true)
		MustSucceed(low.Write(sampleAt(low, key, 11)))
		var high opened
		Eventually(ctx, highs).Should(Receive(&high))
		Expect(high.err).ToNot(HaveOccurred())
		Expect(low.Close()).To(Succeed())
		Expect(high.w.Close()).To(Succeed())
		Expect(streamed(writes, key, 11)).To(Or(
			Equal([]string{"low", "high"}),
			Equal([]string{"high"}),
		))
	},
		Entry("a leased virtual channel", virtual),
		Entry("a stored channel", stored),
	)
})
