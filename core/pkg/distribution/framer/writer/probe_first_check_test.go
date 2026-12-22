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
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Probe: the first sample before a person", func() {
	DescribeTable("Should tell a refused sample from a lost one",
		func(ctx SpecContext, sync bool) {
			const (
				s     = telem.MillisecondTS
				tries = 1500
			)
			var missing, streamedLost, refused int
			for range tries {
				db := mustOpenLogDBOnFS(ctx, fs.NewMem())
				clock, valve := db.createIndexed(ctx, telem.Uint8T)
				keys := channel.Keys{channel.Key(clock), channel.Key(valve)}
				at := func(stamp telem.TimeStamp) frame.Frame {
					return frame.NewMulti(keys, []telem.Series{
						telem.NewSeriesV(stamp), telem.NewSeriesV(uint8(stamp / s)),
					})
				}
				bg := context.WithoutCancel(ctx)
				w := MustSucceed(db.svc.Open(bg, writer.Config{
					Keys:           keys,
					ControlSubject: testSubject,
					Authorities:    []control.Authority{100},
					SkipsLate:      new(true),
					Sync:           new(sync),
				}))
				if !MustSucceed(w.Write(at(10 * s))) {
					refused++
				}
				person := MustSucceed(db.svc.Open(bg, writer.Config{
					Keys:           keys,
					Start:          20 * s,
					ControlSubject: control.Subject{Key: "person", Name: "person"},
				}))
				Expect(person.Write(at(20 * s))).To(BeTrue())
				Expect(person.Close()).To(Succeed())
				Expect(w.Write(at(20 * s))).To(BeTrue())
				Expect(w.Write(at(21 * s))).To(BeTrue())
				Expect(w.Close()).To(Succeed())
				var stored, sent []uint8
				key := cesium.ChannelKey(valve)
				fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, key))
				for _, series := range fr.Get(key).Series {
					stored = append(stored, series.Unmarshal[uint8]()...)
				}
				for more := true; more; {
					select {
					case rel := <-db.writes.Outlet():
						for _, series := range rel.Frame.Get(keys[1]).Series {
							sent = append(sent, series.Unmarshal[uint8]()...)
						}
					default:
						more = false
					}
				}
				if len(stored) != 3 {
					missing++
					Expect(stored).To(Equal([]uint8{20, 21}))
				}
				if len(sent) != len(stored) {
					streamedLost++
				}
			}
			GinkgoWriter.Printf(
				"PROBE sync=%t tries=%d missing=%d sent-not-stored=%d refused=%d\n",
				sync, tries, missing, streamedLost, refused,
			)
			Expect(streamedLost).To(BeZero())
			if sync {
				Expect(missing).To(BeZero())
			}
		},
		Entry("with an answer to each write", true),
		Entry("with no answer", false),
	)
})
