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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	cesiumtestutil "github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the relay order of a data channel that a session takes over",
	func() {
		const start = 10 * telem.SecondTS
		// takeover opens the sessions of a case on data through open. It returns b, a
		// function that the spec calls between the two writes of b, and a function that
		// makes a lead data and returns a, which the spec calls while the second write
		// of b is in flight.
		type takeover func(
			open func(name string, auth control.Authority) *writer.Writer,
			key channel.Key,
		) (b *writer.Writer, between func(), take func() *writer.Writer)
		DescribeTable("Should relay the samples of the old holder, whose write is in "+
			"flight, before the later samples of the new holder",
			func(ctx SpecContext, concurrency control.Concurrency, sessions takeover) {
				r := newTestRelay(10_000)
				db := mustOpenRelayDB(ctx, r)
				src := db.createStored(ctx, telem.Int64T)
				data := GenerateChannelKey()
				Expect(db.CreateChannel(ctx, cesiumtestutil.Channel{
					Key:         data,
					DataType:    telem.Int64T,
					Concurrency: cesiumtestutil.Concurrency(concurrency),
				})).To(Succeed())
				key := channel.Key(data)
				open := func(
					name string,
					auth control.Authority,
				) *writer.Writer {
					GinkgoHelper()
					return MustSucceed(db.svc.Open(ctx, writer.Config{
						ControlSubject:   control.Subject{Key: name, Name: name},
						Keys:             channel.Keys{key},
						TimeOf:           channel.Key(src),
						Start:            start,
						Authorities:      []control.Authority{auth},
						EnableAutoCommit: new(true),
						Sync:             new(true),
					}))
				}
				next := func() frame.Frame {
					GinkgoHelper()
					var res relay.Response
					Eventually(ctx, db.writes.Outlet()).Should(Receive(&res))
					return res.Frame
				}
				// The writer of src stores and relays every stamp first, so no write
				// below waits for the relay of a stamp.
				clock := db.openSession(
					ctx,
					"clock",
					writer.ModePersistStream,
					[]cesium.ChannelKey{src},
					start,
					true,
				)
				Expect(clock.Write(
					clockedFrame(clock, channel.Keys{channel.Key(src)}, 10, 11, 12, 13),
				)).To(BeTrue())
				next()
				b, between, take := sessions(open, key)
				Expect(b.Write(frame.NewUnary(key, telem.NewSeriesV[int64](1)))).
					To(BeTrue())
				between()
				var (
					a     *writer.Writer
					aDone = make(chan bool, 1)
				)
				r.onSend(func() {
					defer GinkgoRecover()
					a = take()
					go func() {
						defer GinkgoRecover()
						aDone <- MustSucceed(
							a.Write(frame.NewUnary(key, telem.NewSeriesV[int64](3))),
						)
					}()
					// The write of a may go on only after the relay of b, which this
					// hook holds.
					Consistently(aDone, 500*time.Millisecond).ShouldNot(Receive())
				})
				MustSucceed(b.Write(frame.NewUnary(key, telem.NewSeriesV[int64](2))))
				Eventually(ctx, aDone).Should(Receive(BeTrue()))
				relayed := make([]int64, 0, 3)
				alignments := make([]telem.Alignment, 0, 3)
				for range 3 {
					for _, s := range next().Get(key).Series {
						relayed = append(relayed, s.Unmarshal[int64]()...)
						alignments = append(alignments, s.Alignment)
					}
				}
				Expect(b.Close()).To(Succeed())
				Expect(a.Close()).To(Succeed())
				Expect(clock.Close()).To(Succeed())
				stored := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
				Expect(DataOf(stored.Get(data))).
					To(Equal(telem.NewSeriesV[int64](1, 2, 3).Data))
				Expect(relayed).To(Equal([]int64{1, 2, 3}))
				Expect(alignments).To(HaveLen(3))
				Expect(alignments[1]).To(BeNumerically(">", alignments[0]))
				Expect(alignments[2]).To(BeNumerically(">", alignments[1]))
			},
			Entry("when both control a shared channel, and the new holder leads it",
				control.ConcurrencyShared,
				takeover(func(
					open func(string, control.Authority) *writer.Writer,
					key channel.Key,
				) (*writer.Writer, func(), func() *writer.Writer) {
					// At one authority, the session that opened first leads. b takes
					// the storage of data from above, and keeps it once it is level
					// with a.
					a := open("a", 100)
					b := open("b", 200)
					return b, func() {
						Expect(b.SetAuthority(writer.Config{
							Keys:        channel.Keys{key},
							Authorities: []control.Authority{100},
						})).To(Succeed())
					}, func() *writer.Writer { return a }
				}),
			),
			Entry("when the new holder opens above it during the write",
				control.ConcurrencyExclusive,
				takeover(func(
					open func(string, control.Authority) *writer.Writer,
					_ channel.Key,
				) (*writer.Writer, func(), func() *writer.Writer) {
					return open("b", 100),
						func() {},
						func() *writer.Writer { return open("a", 200) }
				}),
			),
			Entry("when the new holder raises its authority during the write",
				control.ConcurrencyExclusive,
				takeover(func(
					open func(string, control.Authority) *writer.Writer,
					key channel.Key,
				) (*writer.Writer, func(), func() *writer.Writer) {
					b := open("b", 100)
					a := open("a", 50)
					return b, func() {}, func() *writer.Writer {
						Expect(a.SetAuthority(writer.Config{
							Keys:        channel.Keys{key},
							Authorities: []control.Authority{200},
						})).To(Succeed())
						return a
					}
				}),
			),
		)
	},
)
