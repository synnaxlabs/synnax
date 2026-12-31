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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a command channel that changes hands", func() {
	// The Core stamps the values of the schematic. The Arc task stamps its own on a
	// Driver host whose clock is behind the clock of the Core. When it is behind by
	// less than the schematic has written, its stamps lie among those of the schematic.
	DescribeTable(
		"Should keep the values stamped before the stored data, and refuse those "+
			"stamped among it",
		func(ctx SpecContext, schematicFirst, among bool) {
			var (
				c   = openUseCore(ctx)
				cmd = c.stored(ctx, "cmd", telem.Float64T)
				// A Driver write task reads its command channel as this stream does.
				task = c.streamKeys(ctx, cmd)
				open = func(
					start telem.TimeStamp, timed bool, authority control.Authority,
				) *framer.Writer {
					GinkgoHelper()
					return MustSucceed(c.svc.OpenWriter(ctx, framer.WriterConfig{
						Keys:           cmd,
						Start:          start,
						ArrivalTimed:   &timed,
						Authorities:    []control.Authority{authority},
						ControlSubject: testSubject,
					}))
				}
				value float64
				kept  []float64
				// write writes the next value as frameOf puts it in a frame, and waits
				// until the task gets it.
				write = func(w *framer.Writer, frameOf func(telem.Series) frame.Frame) {
					GinkgoHelper()
					value++
					kept = append(kept, value)
					Expect(w.Write(frameOf(telem.NewSeriesV(value)))).To(BeTrue())
					fr := task.next()
					for fr.Get(cmd[0]).Len() == 0 {
						fr = task.next()
					}
					Expect(fr.Get(cmd[0]).Series).To(HaveLen(1))
					Expect(fr.Get(cmd[0]).Series[0]).To(MatchSeriesDataV(value))
				}
				// at is the last stamp of the Arc task. Its next one is 1 ns later.
				at             = telem.Now() - 2*telem.SecondTS
				schematic, arc *framer.Writer
				stamped        = func(value telem.Series) frame.Frame {
					at++
					return framed(arc, []telem.Series{telem.NewSeriesV(at), value}, cmd)
				}
				writeArc = func() {
					GinkgoHelper()
					for range 5 {
						write(arc, stamped)
					}
				}
				writeSchematic = func() {
					GinkgoHelper()
					for i := range 5 {
						// The next stamps of the Arc task lie among those of the
						// schematic.
						if i == 2 && among {
							at = telem.Now()
						}
						write(schematic, func(value telem.Series) frame.Frame {
							return frame.NewUnary(cmd[0], value)
						})
					}
				}
				// afterSchematic writes values of the Arc task after some of the
				// schematic, and closes the writer of the task.
				afterSchematic = func() {
					GinkgoHelper()
					if !among {
						writeArc()
						Expect(arc.Close()).To(Succeed())
						return
					}
					overlaps := MatchError(ContainSubstring("overlaps its stored data"))
					Expect(arc.Write(stamped(telem.NewSeriesV(-1.0)))).To(BeTrue())
					Expect(arc.Commit()).Error().To(overlaps)
					Expect(arc.Write(stamped(telem.NewSeriesV(-1.0)))).Error().
						To(overlaps)
					Expect(arc.Close()).To(overlaps)
				}
			)
			if schematicFirst {
				schematic = open(telem.Now(), true, 100)
				writeSchematic()
				arc = open(at, false, 200)
				afterSchematic()
				writeSchematic()
				Expect(schematic.Close()).To(Succeed())
			} else {
				arc = open(at, false, 100)
				writeArc()
				schematic = open(telem.Now(), true, 200)
				writeSchematic()
				Expect(schematic.Close()).To(Succeed())
				afterSchematic()
			}
			Consistently(task.responses, 50*time.Millisecond).ShouldNot(Receive())
			var stored []float64
			iter := MustSucceed(c.svc.OpenIterator(ctx, framer.IteratorConfig{
				Keys: cmd, Bounds: telem.TimeRangeMax,
			}))
			for ok := iter.SeekFirst(); ok && iter.Next(framer.IteratorAutoSpan); {
				for _, s := range iter.Value().Get(cmd[0]).Series {
					stored = append(stored, s.Unmarshal[float64]()...)
				}
			}
			Expect(iter.Error()).To(Succeed())
			Expect(iter.Close()).To(Succeed())
			Expect(stored).To(ConsistOf(kept))
		},
		Entry(
			"schematic then Arc, Arc stamps among those of the schematic",
			true,
			true,
		),
		Entry("schematic then Arc, Arc stamps before them", true, false),
		Entry("Arc then schematic, Arc stamps among those of the schematic",
			false, true),
		Entry("Arc then schematic, Arc stamps before them", false, false),
	)
})
