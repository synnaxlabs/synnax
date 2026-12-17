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
	"context"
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

// leasedRecords resolves the records of leased virtual channels.
type leasedRecords map[channel.Key]channel.Channel

func (r leasedRecords) Resolve(
	_ context.Context,
	keys channel.Keys,
) (map[channel.Key]channel.Channel, error) {
	records := make(map[channel.Key]channel.Channel, len(keys))
	for _, k := range keys {
		if ch, ok := r[k]; ok {
			records[k] = ch
		}
	}
	return records, nil
}

var _ = Describe("Check: the stream order of a control handoff", func() {
	var (
		virtual = channel.NewKey(1, 1)
		stored  = channel.NewKey(1, 2)
	)
	// open returns a writer service on a Cesium DB in memory, on the pointer log when
	// pointerLog is true, and the inlet that its writers send their writes to. virtual
	// is a leased virtual channel, and stored is a stored index channel.
	open := func(ctx SpecContext, pointerLog bool) (*writer.Service, *handoffInlet) {
		GinkgoHelper()
		opts := []cesium.Option{cesium.WithFS(xfs.NewMem())}
		if pointerLog {
			opts = append(
				opts,
				cesium.WithPointerLog(),
				cesium.WithLogFileSize(logFileSize),
			)
		}
		db := MustOpenContext(cesium.Open(ctx, "", opts...))
		DeferCleanup(StartRun(db.Run))
		Expect(db.CreateChannel(ctx, cesium.Channel{
			Key:      cesium.ChannelKey(stored),
			IsIndex:  true,
			DataType: telem.TimestampT,
		})).To(Succeed())
		writes := &handoffInlet{Stream: confluence.NewStream[relay.Response](10)}
		svc := MustSucceed(writer.NewService(writer.ServiceConfig{
			TS:                db,
			Writes:            writes,
			RelayStopped:      make(chan struct{}),
			PointerLogEnabled: new(pointerLog),
			Clock:             xtime.Real,
		}))
		svc.SetChannelResolver(leasedRecords{virtual: {
			Leaseholder: virtual.Lease(),
			LocalKey:    virtual.LocalKey(),
			DataType:    telem.Int64T,
			Virtual:     true,
		}})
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
	// streamed returns the writer of each frame in writes, in order: low for the frames
	// that hold low, and high for the rest.
	streamed := func(writes *handoffInlet, low telem.Series) []string {
		GinkgoHelper()
		var order []string
		for len(writes.Outlet()) > 0 {
			var res relay.Response
			Expect(writes.Outlet()).To(Receive(&res))
			if bytes.Equal(SeriesAt(res.Frame, 0).Data, low.Data) {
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
		pointerLog bool,
		key channel.Key,
		lowSample, highSample telem.Series,
	) {
		svc, writes := open(ctx, pointerLog)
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
					_, err = w.Write(frame.NewUnary(key, highSample))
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
		MustSucceed(low.Write(frame.NewUnary(key, lowSample)))
		var high opened
		Eventually(ctx, highs).Should(Receive(&high))
		Expect(high.err).ToNot(HaveOccurred())
		Expect(low.Close()).To(Succeed())
		Expect(high.w.Close()).To(Succeed())
		Expect(streamed(writes, lowSample)).To(Or(
			Equal([]string{"low", "high"}),
			Equal([]string{"high"}),
		))
	},
		Entry(
			"a leased virtual channel",
			false,
			virtual,
			telem.NewSeriesV[int64](1),
			telem.NewSeriesV[int64](2),
		),
		Entry(
			"a stored channel on the old layout",
			false,
			stored,
			telem.NewSeriesSecondsTSV(11),
			telem.NewSeriesSecondsTSV(12),
		),
		Entry(
			"a stored channel on the pointer log",
			true,
			stored,
			telem.NewSeriesSecondsTSV(11),
			telem.NewSeriesSecondsTSV(12),
		),
	)
})
