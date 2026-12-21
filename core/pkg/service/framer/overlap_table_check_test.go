// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package framer_test

import (
	"fmt"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// overlapWriter is what one writer of the command channel saw.
type overlapWriter struct {
	name                        string
	openErr, writeErr, closeErr error
	written, refused, afterErr  int
	firstErrAt                  int
}

func (o overlapWriter) String() string {
	return fmt.Sprintf(
		"%s{written=%d refused=%d okAfterErr=%d firstErrAtWrite=%d open=%v "+
			"write=%v close=%v}",
		o.name, o.written, o.refused, o.afterErr, o.firstErrAt,
		o.openErr, o.writeErr, o.closeErr,
	)
}

var _ = Describe("Overlap table check", func() {
	DescribeTable(
		"Should keep every value of a Core-stamped writer of a command "+
			"channel that hands off to and from a writer whose clock is behind",
		func(ctx SpecContext, schematicFirst bool, lag telem.TimeSpan) {
			idx := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.TimestampT,
				IsIndex:  true,
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, &idx)
			})).To(Succeed())
			cmd := channel.Channel{
				Name:       UniqueChannelName(),
				DataType:   telem.Float64T,
				LocalIndex: idx.LocalKey,
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, &cmd)
			})).To(Succeed())
			// A reader of the command channel, as a Driver write task is.
			s := MustSucceed(framerSvc.NewStreamer(ctx, framer.StreamerConfig{
				Keys:        channel.Keys{cmd.Key()},
				SendOpenAck: true,
			}))
			sCtx, cancel := signal.WithCancel(ctx)
			defer cancel()
			inlet, outlet := confluencetestutil.Attach(s)
			s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			Eventually(outlet.Outlet()).Should(Receive())
			var (
				mu       sync.Mutex
				streamed = map[bool]int{}
				finished = make(chan struct{})
			)
			go func() {
				defer close(finished)
				for res := range outlet.Outlet() {
					for _, sr := range res.Frame.Get(cmd.Key()).Series {
						mu.Lock()
						for _, v := range sr.Unmarshal[float64]() {
							streamed[v >= 100]++
						}
						mu.Unlock()
					}
				}
			}()
			schematic := overlapWriter{name: "schematic", firstErrAt: -1}
			arc := overlapWriter{name: "arc", firstErrAt: -1}
			var schW, arcW *framer.Writer
			openSchematic := func(authority control.Authority) {
				schW, schematic.openErr = framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           channel.Keys{cmd.Key()},
					Start:          telem.Now(),
					AutoIndex:      new(true),
					Authorities:    []control.Authority{authority},
					ControlSubject: testSubject,
				})
			}
			// The Arc task stamps its own times on a Driver host whose clock is lag
			// behind the Core's.
			openArc := func(authority control.Authority) {
				arcW, arc.openErr = framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           channel.Keys{idx.Key(), cmd.Key()},
					Start:          telem.Now() - telem.TimeStamp(lag),
					Authorities:    []control.Authority{authority, authority},
					ControlSubject: testSubject,
				})
			}
			record := func(o *overlapWriter, ok bool, err error) {
				o.written++
				if err != nil || !ok {
					o.refused++
					if o.firstErrAt < 0 {
						o.firstErrAt = o.written
						o.writeErr = err
					}
					return
				}
				if o.firstErrAt >= 0 {
					o.afterErr++
				}
			}
			var schNext, arcNext float64
			writeSchematic := func(n int) {
				for range n {
					if schW == nil {
						return
					}
					ok, err := schW.Write(
						frame.NewUnary(cmd.Key(), telem.NewSeriesV(schNext)),
					)
					schNext++
					record(&schematic, ok, err)
					time.Sleep(20 * time.Millisecond)
				}
			}
			writeArc := func(n int) {
				for range n {
					if arcW == nil {
						return
					}
					ok, err := arcW.Write(frame.NewMulti(
						channel.Keys{idx.Key(), cmd.Key()},
						[]telem.Series{
							telem.NewSeriesV(telem.Now() - telem.TimeStamp(lag)),
							telem.NewSeriesV(100 + arcNext),
						},
					))
					arcNext++
					record(&arc, ok, err)
					time.Sleep(20 * time.Millisecond)
				}
			}
			closeWriter := func(w *framer.Writer, o *overlapWriter) {
				if w != nil {
					o.closeErr = w.Close()
				}
			}
			const n = 5
			if schematicFirst {
				openSchematic(100)
				writeSchematic(n)
				openArc(200)
				writeArc(n)
				closeWriter(arcW, &arc)
				writeSchematic(n)
				closeWriter(schW, &schematic)
			} else {
				openArc(100)
				writeArc(n)
				openSchematic(200)
				writeSchematic(n)
				closeWriter(schW, &schematic)
				writeArc(n)
				closeWriter(arcW, &arc)
			}
			stored := map[bool]int{}
			it := MustSucceed(framerSvc.OpenIterator(ctx, framer.IteratorConfig{
				Keys:   channel.Keys{cmd.Key()},
				Bounds: telem.TimeRangeMax,
			}))
			for ok := it.SeekFirst() && it.Next(framer.IteratorAutoSpan); ok; ok = it.Next(
				framer.IteratorAutoSpan,
			) {
				for _, sr := range it.Value().Get(cmd.Key()).Series {
					for _, v := range sr.Unmarshal[float64]() {
						stored[v >= 100]++
					}
				}
			}
			Expect(it.Close()).To(Succeed())
			time.Sleep(300 * time.Millisecond)
			inlet.Close()
			Eventually(finished).Should(BeClosed())
			mu.Lock()
			got := map[bool]int{false: streamed[false], true: streamed[true]}
			mu.Unlock()
			GinkgoWriter.Printf(
				"RESULT schematicFirst=%t lag=%s | schematic stored=%d streamed=%d | "+
					"arc stored=%d streamed=%d | %s | %s\n",
				schematicFirst, lag, stored[false], got[false], stored[true],
				got[true], schematic, arc,
			)
			Expect(schematic.closeErr).ToNot(HaveOccurred())
			Expect(stored[false]).To(Equal(schematic.written))
		},
		Entry(
			"schematic then Arc, Arc clock 100ms behind",
			true,
			100*telem.Millisecond,
		),
		Entry("schematic then Arc, Arc clock 2s behind", true, 2*telem.Second),
		Entry(
			"Arc then schematic, Arc clock 100ms behind",
			false,
			100*telem.Millisecond,
		),
		Entry("Arc then schematic, Arc clock 2s behind", false, 2*telem.Second),
	)
})
