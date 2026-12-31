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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the stamps of sessions that take turns on control", func() {
	subject := func(name string) control.Subject {
		return control.Subject{Key: name, Name: name}
	}
	DescribeTable(
		"Should store the samples of each tick at its stamp when control goes "+
			"from A to B and back to A",
		func(ctx SpecContext, bothWrite, commits bool) {
			var (
				host = testutil.NewNode(ctx)
				keys = createData(ctx, host, "turn_one", "turn_two")
				open = func(name string, authority control.Authority) *writer.Writer {
					GinkgoHelper()
					w := MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
						ControlSubject:   subject(name),
						Keys:             keys,
						Start:            10 * telem.SecondTS,
						Authorities:      []control.Authority{authority},
						EnableAutoCommit: new(false),
						Sync:             new(true),
					}))
					DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
					return w
				}
				a, b = open("a", 200), open("b", 100)
				// holders holds the session with control at each tick, and base the
				// first value that each session writes.
				holders = []*writer.Writer{a, a, b, b, a, a}
				base    = map[*writer.Writer]int64{a: 100, b: 200}
			)
			Expect(a.Clocks()[keys[0]]).ToNot(Equal(b.Clocks()[keys[0]]))
			giveB := func(authority control.Authority) {
				GinkgoHelper()
				Expect(b.SetAuthority(writer.Config{
					Keys:           keys,
					Authorities:    []control.Authority{authority},
					ControlSubject: subject("b"),
				})).To(Succeed())
			}
			for tick, holder := range holders {
				switch tick {
				case 2:
					giveB(250)
				case 4:
					giveB(100)
				}
				for _, w := range []*writer.Writer{a, b} {
					if w != holder && !bothWrite {
						continue
					}
					value := base[w] + int64(tick)
					Expect(w.Write(timedFrame(
						w,
						[]telem.TimeStamp{telem.TimeStamp(10 + tick)},
						keys,
						telem.NewSeriesV(value),
						telem.NewSeriesV(-value),
					))).To(Equal(w == holder))
					// The first write of the next holder commits what no commit did.
					if !commits && tick < len(holders)-1 {
						continue
					}
					_, authorized := MustSucceed2(w.Commit())
					Expect(authorized).To(Equal(w == holder))
				}
			}
			read := func(key channel.Key, bounds telem.TimeRange) []int64 {
				GinkgoHelper()
				fr := MustSucceed(host.Storage.TS.Read(
					ctx, bounds, cesium.ChannelKey(key),
				))
				series := fr.Get(cesium.ChannelKey(key))
				out := make([]int64, 0, series.Len())
				for _, s := range series.Series {
					out = append(out, s.Unmarshal[int64]()...)
				}
				return out
			}
			for i, sign := range []int64{1, -1} {
				all := make([]int64, 0, len(holders))
				for tick, holder := range holders {
					value := sign * (base[holder] + int64(tick))
					all = append(all, value)
					stamp := telem.TimeStamp(10+tick) * telem.SecondTS
					Expect(read(keys[i], stamp.SpanRange(telem.Nanosecond))).
						To(Equal([]int64{value}), "tick %d", tick)
				}
				Expect(read(keys[i], telem.TimeRangeMax)).To(Equal(all))
			}
		},
		Entry("when the session with no control writes at each tick too", true, true),
		Entry("when only the session with control writes", false, true),
		Entry("when only the session with control writes, and commits at the end",
			false, false),
	)
})
