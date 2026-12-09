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
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the stamps of data-only sessions that take turns on control",
	func() {
		var (
			host        testutil.Node
			index, data channel.Key
		)
		BeforeEach(func(ctx SpecContext) {
			host = testutil.NewNode(ctx)
			idx := MustSucceed(host.CreateChannels(ctx, []channel.Channel{{
				Name:     "turn_time",
				IsIndex:  true,
				DataType: telem.TimestampT,
			}}))[0]
			index = idx.Key()
			data = MustSucceed(host.CreateChannels(ctx, []channel.Channel{{
				Name:       "turn_data",
				DataType:   telem.Int64T,
				LocalIndex: idx.LocalKey,
			}}))[0].Key()
		})
		subject := func(name string) control.Subject {
			return control.Subject{Key: name, Name: name}
		}
		// open opens a session of key alone at 10 s.
		open := func(
			ctx SpecContext,
			name string,
			key channel.Key,
			authority control.Authority,
		) *writer.Writer {
			GinkgoHelper()
			w := MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
				ControlSubject:   subject(name),
				Keys:             channel.Keys{key},
				Start:            10 * telem.SecondTS,
				Authorities:      []control.Authority{authority},
				EnableAutoCommit: new(false),
				Sync:             new(true),
			}))
			DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
			return w
		}
		// at returns the samples of the data channel that a read of the second that
		// starts at second s returns.
		at := func(ctx SpecContext, s int) []int64 {
			GinkgoHelper()
			series := MustSucceed(host.Storage.TS.Read(
				ctx,
				telem.NewRangeSeconds(s, s+1),
				cesium.ChannelKey(data),
			)).Get(cesium.ChannelKey(data))
			out := make([]int64, 0, series.Len())
			for _, s := range series.Series {
				out = append(out, s.Unmarshal[int64]()...)
			}
			return out
		}

		DescribeTable("Should read each sample of two data-only sessions that open "+
			"first and take turns on control, from A to B to A, at the stamp of its "+
			"tick",
			func(ctx SpecContext, bothWrite bool) {
				c := open(ctx, "index", index, 100)
				a := open(ctx, "a", data, 200)
				b := open(ctx, "b", data, 100)
				// holders holds the session that holds control of the data channel at
				// each tick, and base the first value that each session writes.
				holders := []*writer.Writer{a, a, b, b, a, a}
				base := map[*writer.Writer]int64{a: 100, b: 200}
				for tick, holder := range holders {
					switch tick {
					case 2:
						Expect(b.SetAuthority(writer.Config{
							Keys:           channel.Keys{data},
							Authorities:    []control.Authority{250},
							ControlSubject: subject("b"),
						})).To(Succeed())
					case 4:
						Expect(b.SetAuthority(writer.Config{
							Keys:           channel.Keys{data},
							Authorities:    []control.Authority{100},
							ControlSubject: subject("b"),
						})).To(Succeed())
					}
					stamp := telem.TimeStamp(10+tick) * telem.SecondTS
					Expect(c.Write(frame.NewUnary(index, telem.NewSeriesV(stamp)))).
						To(BeTrue())
					_, authorized := MustSucceed2(c.Commit())
					Expect(authorized).To(BeTrue())
					for _, w := range []*writer.Writer{a, b} {
						if w != holder && !bothWrite {
							continue
						}
						value := base[w] + int64(tick)
						Expect(w.Write(frame.NewUnary(data, telem.NewSeriesV(value)))).
							To(Equal(w == holder))
						_, authorized = MustSucceed2(w.Commit())
						if w == holder {
							Expect(authorized).To(BeTrue())
						}
					}
				}
				for tick, holder := range holders {
					Expect(at(ctx, 10+tick)).To(
						Equal([]int64{base[holder] + int64(tick)}),
						"tick %d",
						tick,
					)
				}
				Expect(at(ctx, 16)).To(BeEmpty())
			},
			Entry("when the session that lacks control writes at each tick too", true),
			Entry("when only the session that holds control writes", false),
		)
	})
