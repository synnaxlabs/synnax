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
	"context"
	"io"
	"slices"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/freighter"
	. "github.com/synnaxlabs/freighter/grpc/testutil"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api"
	"github.com/synnaxlabs/synnax/pkg/api/framer"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/codec"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	svcframer "github.com/synnaxlabs/synnax/pkg/service/framer"
	grpcframer "github.com/synnaxlabs/synnax/pkg/transport/grpc/framer"
	"github.com/synnaxlabs/x/control"
	controlpb "github.com/synnaxlabs/x/control/pb"
	"github.com/synnaxlabs/x/telem"
	telempb "github.com/synnaxlabs/x/telem/pb"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
	"google.golang.org/grpc"
)

func createVirtualChannel(ctx context.Context, dt telem.DataType) channel.Keys {
	GinkgoHelper()
	ch := channel.Channel{Name: UniqueChannelName(), DataType: dt, Virtual: true}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return channelSvc.NewWriter(tx).Create(ctx, &ch)
	})).To(Succeed())
	return channel.Keys{ch.Key()}
}

// countingResolver counts the calls that resolve the data types of channels.
type countingResolver struct {
	codec.ChannelResolver
	calls atomic.Int32
}

func (r *countingResolver) RetrieveDataTypes(
	ctx context.Context,
	keys channel.Keys,
) ([]telem.DataType, error) {
	r.calls.Add(1)
	return r.ChannelResolver.RetrieveDataTypes(ctx, keys)
}

// newClientCodec returns a codec that matches the one the server builds for keys.
func newClientCodec(ctx context.Context, keys channel.Keys) *codec.Codec {
	GinkgoHelper()
	cdc := codec.NewDynamic(apiChannelSvc)
	Expect(cdc.Update(ctx, keys)).To(Succeed())
	return cdc
}

// serve makes srv receive count requests and then send responses. It returns the
// requests it received and the error that stopped it from receiving, if any.
func serve[RQ, RS freighter.Payload](
	srv freighter.StreamServer[RQ, RS],
	count int,
	responses ...RS,
) (<-chan RQ, <-chan error) {
	var (
		requests = make(chan RQ, count)
		errs     = make(chan error, 1)
	)
	srv.BindHandler(func(_ context.Context, s freighter.ServerStream[RQ, RS]) error {
		if !receive(s, count, requests, errs) {
			// Ending the stream cleanly lets the client still read io.EOF.
			return nil
		}
		for _, res := range responses {
			if err := s.Send(res); err != nil {
				return err
			}
		}
		return nil
	})
	return requests, errs
}

// receive reads count requests from s into requests. On a failed read it sends the
// error to errs and returns false.
func receive[RQ, RS freighter.Payload](
	s freighter.ServerStream[RQ, RS],
	count int,
	requests chan<- RQ,
	errs chan<- error,
) bool {
	for range count {
		req, err := s.Receive()
		if err != nil {
			errs <- err
			return false
		}
		requests <- req
	}
	return true
}

// exchange sends requests on stream, closes the send direction, and returns the count
// responses the server sends before it ends the stream.
func exchange[RQ, RS any](
	stream grpc.BidiStreamingClient[RQ, RS],
	count int,
	requests ...*RQ,
) []*RS {
	GinkgoHelper()
	for _, req := range requests {
		Expect(stream.Send(req)).To(Succeed())
	}
	Expect(stream.CloseSend()).To(Succeed())
	responses := make([]*RS, count)
	for i := range responses {
		responses[i] = MustSucceed(stream.Recv())
	}
	Expect(stream.Recv()).Error().To(MatchError(io.EOF))
	return responses
}

var _ = Describe("gRPC Framer Transport", func() {
	Describe("New", func() {
		It("Should bind every framer server onto the API transport", func() {
			Expect(bindable).To(HaveLen(3))
			Expect(bindable).To(ContainElements(
				transport.FrameWriter,
				transport.FrameIterator,
				transport.FrameStreamer,
			))
		})
	})

	Describe("Writer", func() {
		var client grpcframer.FrameWriterServiceClient
		BeforeEach(func() { client = grpcframer.NewFrameWriterServiceClient(conn) })

		It("Should decode a codec buffer after an open command", func(
			ctx SpecContext,
		) {
			keys := createVirtualChannel(ctx, telem.Int32T)
			requests, _ := serve(transport.FrameWriter, 2)
			buf := MustSucceed(newClientCodec(ctx, keys).Encode(
				ctx,
				frame.NewMulti(keys, []telem.Series{telem.NewSeriesV[int32](1, 2, 3)}),
			))
			exchange(
				MustSucceed(client.Exec(ctx)),
				0,
				&grpcframer.WriterRequest{
					Command: int32(framer.WriterCommandOpen),
					Config:  &grpcframer.WriterConfig{Keys: keys.Uint32()},
				},
				&grpcframer.WriterRequest{
					Command: int32(framer.WriterCommandWrite),
					Buffer:  buf,
				},
			)
			var open, write framer.WriterRequest
			Eventually(requests).Should(Receive(&open))
			Expect(open.Command).To(Equal(framer.WriterCommandOpen))
			Expect(open.Config.Keys).To(Equal(keys))
			Eventually(requests).Should(Receive(&write))
			Expect(write.Command).To(Equal(framer.WriterCommandWrite))
			Expect(channel.Keys(write.Frame.KeysSlice())).To(Equal(keys))
			Expect(
				SeriesAt(write.Frame, 0),
			).To(MatchSeriesData(telem.NewSeriesV[int32](1, 2, 3)))
		})

		It("Should decode a protobuf frame", func(ctx SpecContext) {
			keys := createVirtualChannel(ctx, telem.Int32T)
			requests, _ := serve(transport.FrameWriter, 1)
			fr := frame.NewMulti(keys, []telem.Series{telem.NewSeriesV[int32](4, 5, 6)})
			exchange(
				MustSucceed(client.Exec(ctx)),
				0,
				&grpcframer.WriterRequest{
					Command: int32(framer.WriterCommandWrite),
					Frame:   MustSucceed(telempb.FrameToPB(fr.Frame)),
				},
			)
			var write framer.WriterRequest
			Eventually(requests).Should(Receive(&write))
			Expect(channel.Keys(write.Frame.KeysSlice())).To(Equal(keys))
			Expect(
				SeriesAt(write.Frame, 0),
			).To(MatchSeriesData(telem.NewSeriesV[int32](4, 5, 6)))
		})

		It("Should fail to receive a buffer that does not decode", func(
			ctx SpecContext,
		) {
			keys := createVirtualChannel(ctx, telem.Int32T)
			_, errs := serve(transport.FrameWriter, 2)
			exchange(
				MustSucceed(client.Exec(ctx)),
				0,
				&grpcframer.WriterRequest{
					Command: int32(framer.WriterCommandOpen),
					Config:  &grpcframer.WriterConfig{Keys: keys.Uint32()},
				},
				&grpcframer.WriterRequest{
					Command: int32(framer.WriterCommandWrite),
					Buffer:  []byte{0x01, 0x02},
				},
			)
			Eventually(errs).Should(Receive(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("remote sent a frame that ends early")),
			)))
		})

		It("Should receive an open command for a missing channel", func(
			ctx SpecContext,
		) {
			missing := distchannel.NewKey(1, 999999)
			requests, _ := serve(transport.FrameWriter, 1)
			exchange(
				MustSucceed(client.Exec(ctx)),
				0,
				&grpcframer.WriterRequest{
					Command: int32(framer.WriterCommandOpen),
					Config:  &grpcframer.WriterConfig{Keys: []uint32{uint32(missing)}},
				},
			)
			var open framer.WriterRequest
			Eventually(requests).Should(Receive(&open))
			Expect(open.Command).To(Equal(framer.WriterCommandOpen))
			Expect(open.Config.Keys).To(Equal(channel.Keys{missing}))
		})

		It("Should not resolve the keys of an open or set authority command", func(
			ctx SpecContext,
		) {
			keys := createVirtualChannel(ctx, telem.Int32T)
			resolver := &countingResolver{ChannelResolver: apiChannelSvc}
			var (
				t    api.Transport
				pool *Pool
			)
			addr := StartServer(func(reg grpc.ServiceRegistrar, p *Pool) {
				grpcframer.New(&t, resolver, api.NewErrorCodec(), alamos.Instrumentation{}).
					BindTo(reg)
				pool = p
			})
			c := MustSucceed(pool.Acquire(addr))
			requests, _ := serve(t.FrameWriter, 4)
			setAuthority := &grpcframer.WriterRequest{
				Command: int32(framer.WriterCommandSetAuthority),
				Config: &grpcframer.WriterConfig{
					Keys:        keys.Uint32(),
					Authorities: []uint32{100},
				},
			}
			exchange(
				MustSucceed(grpcframer.NewFrameWriterServiceClient(c).Exec(ctx)),
				0,
				&grpcframer.WriterRequest{
					Command: int32(framer.WriterCommandOpen),
					Config:  &grpcframer.WriterConfig{Keys: keys.Uint32()},
				},
				setAuthority,
				setAuthority,
				setAuthority,
			)
			for range 4 {
				Eventually(requests).Should(Receive())
			}
			Expect(resolver.calls.Load()).To(BeZero())
		})

		It("Should receive a set authority command for a missing channel", func(
			ctx SpecContext,
		) {
			keys := createVirtualChannel(ctx, telem.Int32T)
			missing := distchannel.NewKey(1, 999999)
			requests, _ := serve(transport.FrameWriter, 3)
			buf := MustSucceed(newClientCodec(ctx, keys).Encode(
				ctx,
				frame.NewMulti(keys, []telem.Series{telem.NewSeriesV[int32](1, 2, 3)}),
			))
			exchange(
				MustSucceed(client.Exec(ctx)),
				0,
				&grpcframer.WriterRequest{
					Command: int32(framer.WriterCommandOpen),
					Config:  &grpcframer.WriterConfig{Keys: keys.Uint32()},
				},
				&grpcframer.WriterRequest{
					Command: int32(framer.WriterCommandSetAuthority),
					Config: &grpcframer.WriterConfig{
						Keys:        []uint32{uint32(missing)},
						Authorities: []uint32{100},
					},
				},
				&grpcframer.WriterRequest{
					Command: int32(framer.WriterCommandWrite),
					Buffer:  buf,
				},
			)
			var open, set, write framer.WriterRequest
			Eventually(requests).Should(Receive(&open))
			Eventually(requests).Should(Receive(&set))
			Expect(set.Command).To(Equal(framer.WriterCommandSetAuthority))
			Expect(set.Config.Keys).To(Equal(channel.Keys{missing}))
			Eventually(requests).Should(Receive(&write))
			Expect(channel.Keys(write.Frame.KeysSlice())).To(Equal(keys))
		})

		It("Should translate the time fields of an open command", func(
			ctx SpecContext,
		) {
			keys := createVirtualChannel(ctx, telem.Int32T)
			requests, _ := serve(transport.FrameWriter, 1)
			exchange(
				MustSucceed(client.Exec(ctx)),
				0,
				&grpcframer.WriterRequest{
					Command: int32(framer.WriterCommandOpen),
					Config: &grpcframer.WriterConfig{
						Keys:         keys.Uint32(),
						ArrivalTimed: true,
						TimeOf:       7,
						TimeGroups: []*grpcframer.TimeGroup{
							{Keys: []uint32{3, 4}},
							{Keys: []uint32{5}},
						},
					},
				},
			)
			var open framer.WriterRequest
			Eventually(requests).Should(Receive(&open))
			Expect(open.Config.ArrivalTimed).To(BeTrue())
			Expect(open.Config.TimeOf).To(Equal(channel.Key(7)))
			Expect(open.Config.TimeGroups).To(Equal(
				[]channel.Keys{{3, 4}, {5}},
			))
		})

		It("Should translate the control subject of an open command", func(
			ctx SpecContext,
		) {
			keys := createVirtualChannel(ctx, telem.Int32T)
			requests, _ := serve(transport.FrameWriter, 1)
			exchange(
				MustSucceed(client.Exec(ctx)),
				0,
				&grpcframer.WriterRequest{
					Command: int32(framer.WriterCommandOpen),
					Config: &grpcframer.WriterConfig{
						Keys: keys.Uint32(),
						ControlSubject: &controlpb.WriterSubject{
							Name:   "rig",
							Group:  3,
							Source: &controlpb.Reference{Type: "task", Key: "1"},
						},
					},
				},
			)
			var open framer.WriterRequest
			Eventually(requests).Should(Receive(&open))
			Expect(open.Config.ControlSubject).To(Equal(control.WriterSubject{
				Name:   "rig",
				Group:  3,
				Source: &control.Reference{Type: "task", Key: "1"},
			}))
		})

		It("Should translate the data types of an open command", func(
			ctx SpecContext,
		) {
			keys := createVirtualChannel(ctx, telem.Int32T)
			requests, _ := serve(transport.FrameWriter, 1)
			exchange(
				MustSucceed(client.Exec(ctx)),
				0,
				&grpcframer.WriterRequest{
					Command: int32(framer.WriterCommandOpen),
					Config: &grpcframer.WriterConfig{
						Keys:      keys.Uint32(),
						DataTypes: map[uint32]string{uint32(keys[0]): "float32"},
					},
				},
			)
			var open framer.WriterRequest
			Eventually(requests).Should(Receive(&open))
			Expect(open.Config.DataTypes).To(Equal(
				map[channel.Key]telem.DataType{keys[0]: telem.Float32T},
			))
		})

		DescribeTable(
			"Should send the command, end, and authorization of a response",
			func(ctx SpecContext, authorized bool) {
				serve(transport.FrameWriter, 1, framer.WriterResponse{
					Command:    framer.WriterCommandCommit,
					End:        telem.TimeStamp(123),
					Authorized: authorized,
				})
				res := exchange(
					MustSucceed(client.Exec(ctx)),
					1,
					&grpcframer.WriterRequest{
						Command: int32(framer.WriterCommandCommit),
					},
				)[0]
				Expect(res.Command).To(Equal(int32(framer.WriterCommandCommit)))
				Expect(res.End).To(Equal(int64(123)))
				Expect(res.Unauthorized).To(Equal(!authorized))
			},
			Entry("authorized", true),
			Entry("unauthorized", false),
		)

		It("Should say that a commit has unsaved writes", func(ctx SpecContext) {
			serve(transport.FrameWriter, 1, framer.WriterResponse{
				Command: framer.WriterCommandCommit,
				Unsaved: true,
			})
			res := exchange(
				MustSucceed(client.Exec(ctx)),
				1,
				&grpcframer.WriterRequest{
					Command: int32(framer.WriterCommandCommit),
				},
			)[0]
			Expect(res.Unsaved).To(BeTrue())
		})

		It("Should send the clocks of the open reply", func(ctx SpecContext) {
			serve(transport.FrameWriter, 1, framer.WriterResponse{
				Command: framer.WriterCommandOpen,
				Clocks:  channel.Keys{3, 7},
			})
			res := exchange(
				MustSucceed(client.Exec(ctx)),
				1,
				&grpcframer.WriterRequest{
					Command: int32(framer.WriterCommandOpen),
				},
			)[0]
			Expect(res.Clocks).To(Equal([]uint32{3, 7}))
		})

		It("Should send the subject key of the open reply", func(ctx SpecContext) {
			serve(transport.FrameWriter, 1, framer.WriterResponse{
				Command:    framer.WriterCommandOpen,
				SubjectKey: "7f0c",
			})
			res := exchange(
				MustSucceed(client.Exec(ctx)),
				1,
				&grpcframer.WriterRequest{
					Command: int32(framer.WriterCommandOpen),
				},
			)[0]
			Expect(res.SubjectKey).To(Equal("7f0c"))
		})

		It("Should send the late samples of a write", func(ctx SpecContext) {
			serve(transport.FrameWriter, 1, framer.WriterResponse{
				Command: framer.WriterCommandWrite,
				Late: []svcframer.WriterLate{{
					Clock:   3,
					Keys:    channel.Keys{4, 5},
					Samples: 2,
					Stamp:   7,
					Last:    9,
					Outcome: svcframer.WriterLateOutcomeOld,
				}},
			})
			res := exchange(
				MustSucceed(client.Exec(ctx)),
				1,
				&grpcframer.WriterRequest{
					Command: int32(framer.WriterCommandWrite),
				},
			)[0]
			Expect(res.Late).To(HaveLen(1))
			Expect(res.Late[0].Clock).To(Equal(uint32(3)))
			Expect(res.Late[0].Keys).To(Equal([]uint32{4, 5}))
			Expect(res.Late[0].Samples).To(Equal(int64(2)))
			Expect(res.Late[0].Stamp).To(Equal(int64(7)))
			Expect(res.Late[0].Last).To(Equal(int64(9)))
			Expect(res.Late[0].Outcome).To(Equal(int32(1)))
		})

		It("Should read the option of a writer that skips late samples", func(
			ctx SpecContext,
		) {
			requests, _ := serve(transport.FrameWriter, 1)
			exchange(
				MustSucceed(client.Exec(ctx)),
				0,
				&grpcframer.WriterRequest{
					Command: int32(framer.WriterCommandOpen),
					Config:  &grpcframer.WriterConfig{SkipsLate: true},
				},
			)
			var open framer.WriterRequest
			Eventually(requests).Should(Receive(&open))
			Expect(open.Config.SkipsLate).To(BeTrue())
		})

		Describe("Late requests", func() {
			var write func(sent time.Duration) *grpcframer.WriterRequest
			BeforeEach(func(ctx SpecContext) {
				keys := createVirtualChannel(ctx, telem.Int32T)
				fr := frame.NewUnary(keys[0], telem.NewSeriesV[int32](1))
				write = func(sent time.Duration) *grpcframer.WriterRequest {
					GinkgoHelper()
					return &grpcframer.WriterRequest{
						Command: int32(framer.WriterCommandWrite),
						Frame:   MustSucceed(telempb.FrameToPB(fr.Frame)),
						Sent:    int64(sent),
					}
				}
			})
			open := &grpcframer.WriterRequest{
				Command: int32(framer.WriterCommandOpen),
				Config:  &grpcframer.WriterConfig{AnswersEchoes: true},
			}
			eventTime := func(requests <-chan framer.WriterRequest) telem.TimeSpan {
				GinkgoHelper()
				var req framer.WriterRequest
				Eventually(requests).Should(Receive(&req))
				return SeriesAt(req.Frame, 0).EventTime
			}

			It(
				"Should ask once for an echo and count the delay",
				func(ctx SpecContext) {
					requests, _ := serve(transport.FrameWriter, 5)
					stream := MustSucceed(client.Exec(ctx))
					Expect(stream.Send(open)).To(Succeed())
					Eventually(requests).Should(Receive())
					Expect(stream.Send(write(100 * time.Second))).To(Succeed())
					first := eventTime(requests)
					for range 3 {
						Expect(stream.Send(write(90 * time.Second))).To(Succeed())
					}
					Expect(MustSucceed(stream.Recv()).EchoRequested).To(BeTrue())
					Expect(stream.Send(&grpcframer.WriterRequest{
						Echo: true,
						Sent: int64(100 * time.Second),
					})).To(Succeed())
					for range 3 {
						// The delay is 10 s, less the time that the echo took.
						Expect(eventTime(requests)).
							To(BeNumerically("~", first-10*telem.Second, 5*telem.Second))
					}
					Expect(stream.Recv()).Error().To(MatchError(io.EOF))
				},
			)

			It("Should neither ask nor hold when the client does not answer echoes",
				func(ctx SpecContext) {
					requests, _ := serve(transport.FrameWriter, 2)
					stream := MustSucceed(client.Exec(ctx))
					Expect(stream.Send(write(100 * time.Second))).To(Succeed())
					first := eventTime(requests)
					Expect(stream.Send(write(90 * time.Second))).To(Succeed())
					// A later uptime can be slightly lower.
					Expect(eventTime(requests)).
						To(BeNumerically(">=", first-telem.Second))
					Expect(stream.Recv()).Error().To(MatchError(io.EOF))
				})

			It("Should send nothing to a client that does not tell when it sent",
				func(ctx SpecContext) {
					requests, _ := serve(transport.FrameWriter, 4)
					stream := MustSucceed(client.Exec(ctx))
					Expect(stream.Send(open)).To(Succeed())
					Eventually(requests).Should(Receive())
					for range 3 {
						Expect(stream.Send(write(0))).To(Succeed())
						Expect(eventTime(requests)).To(BeZero())
					}
					Expect(stream.Recv()).Error().To(MatchError(io.EOF))
				})
		})

		It("Should give each series the time of its event", func(ctx SpecContext) {
			keys := append(
				createVirtualChannel(ctx, telem.Int32T),
				createVirtualChannel(ctx, telem.Int32T)...,
			)
			fr := frame.NewMulti(keys, []telem.Series{
				telem.NewSeriesV[int32](1),
				telem.NewSeriesV[int32](2),
			})
			write := func(
				sent time.Duration,
				ages map[uint32]int64,
			) *grpcframer.WriterRequest {
				GinkgoHelper()
				return &grpcframer.WriterRequest{
					Command: int32(framer.WriterCommandWrite),
					Frame:   MustSucceed(telempb.FrameToPB(fr.Frame)),
					Sent:    int64(sent),
					Ages:    ages,
				}
			}
			requests, _ := serve(transport.FrameWriter, 4)
			// A later uptime can be slightly lower.
			before := telem.TimeSpan(xtime.Uptime()) - telem.Second
			exchange(
				MustSucceed(client.Exec(ctx)),
				0,
				write(100*time.Second, nil),
				write(100*time.Second, map[uint32]int64{
					uint32(keys[1]): int64(3 * time.Second),
				}),
				write(100*time.Second, map[uint32]int64{uint32(keys[0]): -1}),
				write(0, map[uint32]int64{uint32(keys[0]): 1}),
			)
			eventTimes := func() (first, second telem.TimeSpan) {
				GinkgoHelper()
				var req framer.WriterRequest
				Eventually(requests).Should(Receive(&req))
				return SeriesAt(
						req.Frame,
						0,
					).EventTime, SeriesAt(
						req.Frame,
						1,
					).EventTime
			}
			after := func() telem.TimeSpan {
				return telem.TimeSpan(xtime.Uptime()) + telem.Second
			}

			first, second := eventTimes()
			Expect(
				first,
			).To(And(BeNumerically(">=", before), BeNumerically("<=", after())))
			Expect(second).To(Equal(first))

			next, older := eventTimes()
			Expect(next).To(BeNumerically(">=", first-telem.Second))
			Expect(older).To(Equal(next - 3*telem.Second))

			unknown, fresh := eventTimes()
			Expect(unknown).To(BeZero())
			Expect(
				fresh,
			).To(And(BeNumerically(">=", before), BeNumerically("<=", after())))

			first, second = eventTimes()
			Expect(first).To(BeZero())
			Expect(second).To(BeZero())
		})
	})

	Describe("Iterator", func() {
		var client grpcframer.FrameIteratorServiceClient
		BeforeEach(func() { client = grpcframer.NewFrameIteratorServiceClient(conn) })

		openRequest := func(keys channel.Keys) *grpcframer.IteratorRequest {
			GinkgoHelper()
			return &grpcframer.IteratorRequest{
				Command:    int32(framer.IteratorCommandSeekGE),
				Keys:       keys.Uint32(),
				ChunkSize:  100,
				Span:       5,
				Stamp:      7,
				Bounds:     &telempb.TimeRange{Start: 1, End: 9},
				Contiguous: true,
			}
		}

		It("Should translate the request and encode data with the codec", func(
			ctx SpecContext,
		) {
			keys := createVirtualChannel(ctx, telem.Int32T)
			requests, _ := serve(transport.FrameIterator, 1, framer.IteratorResponse{
				Variant: framer.IteratorResponseVariantData,
				Command: framer.IteratorCommandNext,
				Frame: frame.NewMulti(
					keys,
					[]telem.Series{telem.NewSeriesV[int32](1, 2, 3)},
				),
			})
			res := exchange(MustSucceed(client.Exec(ctx)), 1, openRequest(keys))[0]
			var req framer.IteratorRequest
			Eventually(requests).Should(Receive(&req))
			Expect(req).To(Equal(framer.IteratorRequest{
				Command:    framer.IteratorCommandSeekGE,
				Keys:       keys,
				ChunkSize:  100,
				Span:       5,
				Stamp:      7,
				Bounds:     telem.TimeRange{Start: 1, End: 9},
				Contiguous: true,
			}))
			Expect(res.Variant).To(Equal(int32(framer.IteratorResponseVariantData)))
			Expect(res.Frame).To(BeNil())
			fr := MustSucceed(newClientCodec(ctx, keys).Decode(res.Buffer))
			Expect(channel.Keys(fr.KeysSlice())).To(Equal(keys))
			Expect(
				SeriesAt(fr, 0),
			).To(MatchSeriesData(telem.NewSeriesV[int32](1, 2, 3)))
		})

		It("Should send an ack without a frame or a buffer", func(ctx SpecContext) {
			keys := createVirtualChannel(ctx, telem.Int32T)
			serve(transport.FrameIterator, 1, framer.IteratorResponse{
				Variant: framer.IteratorResponseVariantAck,
				Command: framer.IteratorCommandNext,
				Ack:     true,
			})
			res := exchange(MustSucceed(client.Exec(ctx)), 1, openRequest(keys))[0]
			Expect(res.Variant).To(Equal(int32(framer.IteratorResponseVariantAck)))
			Expect(res.Command).To(Equal(int32(framer.IteratorCommandNext)))
			Expect(res.Ack).To(BeTrue())
			Expect(res.Buffer).To(BeEmpty())
			Expect(res.Frame).To(BeNil())
			Expect(res.Error).To(BeNil())
		})

		It("Should send the error of an ack", func(ctx SpecContext) {
			keys := createVirtualChannel(ctx, telem.Int32T)
			serve(transport.FrameIterator, 1, framer.IteratorResponse{
				Variant: framer.IteratorResponseVariantAck,
				Command: framer.IteratorCommandError,
				Error:   validate.ErrValidation,
			})
			res := exchange(MustSucceed(client.Exec(ctx)), 1, openRequest(keys))[0]
			Expect(res.Error).ToNot(BeNil())
			Expect(res.Error.Type).To(Equal("sy.validation"))
		})

		It("Should send a frame without the codec when no request names keys", func(
			ctx SpecContext,
		) {
			keys := createVirtualChannel(ctx, telem.Int32T)
			serve(transport.FrameIterator, 1, framer.IteratorResponse{
				Variant: framer.IteratorResponseVariantData,
				Frame: frame.NewMulti(
					keys,
					[]telem.Series{telem.NewSeriesV[int32](4, 5)},
				),
			})
			res := exchange(
				MustSucceed(client.Exec(ctx)),
				1,
				&grpcframer.IteratorRequest{Command: int32(framer.IteratorCommandNext)},
			)[0]
			Expect(res.Buffer).To(BeEmpty())
			fr := MustSucceed(telempb.FrameFromPB[channel.Key](res.Frame))
			Expect(fr.KeysSlice()).To(Equal([]channel.Key(keys)))
			Expect(
				SeriesAt(fr, 0),
			).To(MatchSeriesData(telem.NewSeriesV[int32](4, 5)))
		})
	})

	Describe("Streamer", func() {
		var client grpcframer.FrameStreamerServiceClient
		BeforeEach(func() { client = grpcframer.NewFrameStreamerServiceClient(conn) })

		It("Should encode frames with the codec once a request names keys", func(
			ctx SpecContext,
		) {
			keys := createVirtualChannel(ctx, telem.Int64T)
			requests, _ := serve(transport.FrameStreamer, 1, framer.StreamerResponse{
				Frame: frame.NewMulti(
					keys,
					[]telem.Series{telem.NewSeriesV[int64](10, 20, 30)},
				),
			})
			res := exchange(
				MustSucceed(client.Exec(ctx)),
				1,
				&grpcframer.StreamerRequest{Keys: keys.Uint32()},
			)[0]
			var req framer.StreamerRequest
			Eventually(requests).Should(Receive(&req))
			Expect(req.Keys).To(Equal(keys))
			Expect(res.Frame).To(BeNil())
			fr := MustSucceed(newClientCodec(ctx, keys).Decode(res.Buffer))
			Expect(channel.Keys(fr.KeysSlice())).To(Equal(keys))
			Expect(
				SeriesAt(fr, 0),
			).To(MatchSeriesData(telem.NewSeriesV[int64](10, 20, 30)))
		})

		It(
			"Should answer an echo request without passing it on",
			func(ctx SpecContext) {
				requests, _ := serve(
					transport.FrameStreamer,
					2,
					framer.StreamerResponse{Ack: true},
				)
				stream := MustSucceed(client.Exec(ctx))
				Expect(stream.Send(&grpcframer.StreamerRequest{})).To(Succeed())
				Eventually(requests).Should(Receive())
				before := xtime.Uptime()
				Expect(
					stream.Send(&grpcframer.StreamerRequest{EchoRequested: true}),
				).To(Succeed())
				echo := MustSucceed(stream.Recv())
				Expect(echo.Echo).To(BeTrue())
				// A later uptime can be slightly lower.
				Expect(echo.Sent).To(BeNumerically(">=", before-time.Second))
				Expect(
					stream.Send(&grpcframer.StreamerRequest{DownsampleFactor: 3}),
				).To(Succeed())
				var next framer.StreamerRequest
				Eventually(requests).Should(Receive(&next))
				Expect(next.DownsampleFactor).To(Equal(uint32(3)))
				By("Telling in the first response that it answers echoes")
				first := MustSucceed(stream.Recv())
				Expect(first.Ack).To(BeTrue())
				Expect(first.AnswersEchoes).To(BeTrue())
				Expect(first.Sent).To(BeNumerically(">=", echo.Sent-int64(time.Second)))
			},
		)

		It("Should send the age of each series that waited", func(ctx SpecContext) {
			keys := slices.Concat(
				createVirtualChannel(ctx, telem.Int64T),
				createVirtualChannel(ctx, telem.Int64T),
				createVirtualChannel(ctx, telem.Int64T),
			)
			now := telem.TimeSpan(xtime.Uptime())
			response := func(
				keys channel.Keys,
				eventTimes ...telem.TimeSpan,
			) framer.StreamerResponse {
				GinkgoHelper()
				series := make([]telem.Series, len(eventTimes))
				for i, eventTime := range eventTimes {
					series[i] = telem.NewSeriesV[int64](1)
					series[i].EventTime = eventTime
				}
				return framer.StreamerResponse{Frame: frame.NewMulti(keys, series)}
			}
			waited := response(
				channel.Keys{keys[0], keys[1], keys[1], keys[2]},
				now-7*telem.Second, now-9*telem.Second, now-3*telem.Second, 0,
			)
			unknown := response(keys[:1], 0)
			check := func(waited, unknown *grpcframer.StreamerResponse) {
				GinkgoHelper()
				since := waited.Sent - int64(now)
				Expect(telem.TimeSpan(since)).To(BeNumerically(">", -telem.Second))
				Expect(waited.Ages).To(Equal(map[uint32]int64{
					uint32(keys[0]): since + int64(7*telem.Second),
					uint32(keys[1]): since + int64(3*telem.Second),
					uint32(keys[2]): -1,
				}))
				Expect(unknown.Sent).To(BeZero())
				Expect(unknown.Ages).To(BeEmpty())
			}

			By("Encoding the frames with the codec")
			serve(transport.FrameStreamer, 1, waited, unknown)
			res := exchange(
				MustSucceed(client.Exec(ctx)),
				2,
				&grpcframer.StreamerRequest{Keys: keys.Uint32()},
			)
			Expect(res[0].Buffer).ToNot(BeEmpty())
			check(res[0], res[1])

			By("Sending the frames in their proto form")
			serve(transport.FrameStreamer, 1, waited, unknown)
			res = exchange(
				MustSucceed(client.Exec(ctx)),
				2,
				&grpcframer.StreamerRequest{},
			)
			Expect(res[0].Frame).ToNot(BeNil())
			check(res[0], res[1])
		})

		It("Should send an empty frame with no buffer", func(ctx SpecContext) {
			keys := createVirtualChannel(ctx, telem.Int64T)
			serve(transport.FrameStreamer, 1, framer.StreamerResponse{Ack: true})
			res := exchange(
				MustSucceed(client.Exec(ctx)),
				1,
				&grpcframer.StreamerRequest{Keys: keys.Uint32()},
			)[0]
			Expect(res.Ack).To(BeTrue())
			Expect(res.Buffer).To(BeEmpty())
			Expect(res.Frame).To(BeNil())
		})

		It("Should keep the codec when a later request names no keys", func(
			ctx SpecContext,
		) {
			keys := createVirtualChannel(ctx, telem.Int64T)
			serve(transport.FrameStreamer, 2, framer.StreamerResponse{
				Frame: frame.NewMulti(
					keys,
					[]telem.Series{telem.NewSeriesV[int64](1, 2, 3)},
				),
			})
			res := exchange(
				MustSucceed(client.Exec(ctx)),
				1,
				&grpcframer.StreamerRequest{Keys: keys.Uint32()},
				&grpcframer.StreamerRequest{},
			)[0]
			fr := MustSucceed(newClientCodec(ctx, keys).Decode(res.Buffer))
			Expect(
				SeriesAt(fr, 0),
			).To(MatchSeriesData(telem.NewSeriesV[int64](1, 2, 3)))
		})

		It(
			"Should encode the frames after a later request's Applied under its keys",
			func(
				ctx SpecContext,
			) {
				a := createVirtualChannel(ctx, telem.Int64T)
				b := createVirtualChannel(ctx, telem.Int64T)
				both := append(slices.Clone(a), b...)
				serve(
					transport.FrameStreamer,
					2,
					framer.StreamerResponse{
						Frame: frame.NewMulti(
							a,
							[]telem.Series{telem.NewSeriesV[int64](1)},
						),
					},
					framer.StreamerResponse{
						Frame: frame.NewMulti(
							b,
							[]telem.Series{telem.NewSeriesV[int64](2)},
						),
						Applied: 1,
					},
				)
				res := exchange(
					MustSucceed(client.Exec(ctx)),
					2,
					&grpcframer.StreamerRequest{Keys: a.Uint32()},
					&grpcframer.StreamerRequest{Keys: both.Uint32()},
				)
				dec := newClientCodec(ctx, a)
				Expect(dec.Update(ctx, both)).To(Succeed())
				first := MustSucceed(dec.Decode(res[0].Buffer))
				Expect(channel.Keys(first.KeysSlice())).To(Equal(a))
				second := MustSucceed(dec.Decode(res[1].Buffer))
				Expect(channel.Keys(second.KeysSlice())).To(Equal(b))
				Expect(
					SeriesAt(second, 0),
				).To(MatchSeriesData(telem.NewSeriesV[int64](2)))
			},
		)

		It("Should apply the keys of a request at an empty response's Applied", func(
			ctx SpecContext,
		) {
			a := createVirtualChannel(ctx, telem.Int64T)
			b := createVirtualChannel(ctx, telem.Int64T)
			both := append(slices.Clone(a), b...)
			serve(
				transport.FrameStreamer,
				2,
				framer.StreamerResponse{Ack: true, Applied: 1},
				framer.StreamerResponse{
					Frame: frame.NewMulti(
						b,
						[]telem.Series{telem.NewSeriesV[int64](2)},
					),
					Applied: 1,
				},
			)
			res := exchange(
				MustSucceed(client.Exec(ctx)),
				2,
				&grpcframer.StreamerRequest{Keys: a.Uint32()},
				&grpcframer.StreamerRequest{Keys: both.Uint32()},
			)
			Expect(res[0].Ack).To(BeTrue())
			Expect(res[0].Buffer).To(BeEmpty())
			dec := newClientCodec(ctx, a)
			Expect(dec.Update(ctx, both)).To(Succeed())
			fr := MustSucceed(dec.Decode(res[1].Buffer))
			Expect(channel.Keys(fr.KeysSlice())).To(Equal(b))
			Expect(SeriesAt(fr, 0)).To(MatchSeriesData(telem.NewSeriesV[int64](2)))
		}, SpecTimeout(10*time.Second))

		It(
			"Should keep the keys of the frames at the Applied of an empty request",
			func(
				ctx SpecContext,
			) {
				a := createVirtualChannel(ctx, telem.Int64T)
				b := createVirtualChannel(ctx, telem.Int64T)
				serve(
					transport.FrameStreamer,
					3,
					framer.StreamerResponse{
						Frame: frame.NewMulti(
							a,
							[]telem.Series{telem.NewSeriesV[int64](1)},
						),
						Applied: 1,
					},
					framer.StreamerResponse{
						Frame: frame.NewMulti(
							b,
							[]telem.Series{telem.NewSeriesV[int64](2)},
						),
						Applied: 2,
					},
				)
				res := exchange(
					MustSucceed(client.Exec(ctx)),
					2,
					&grpcframer.StreamerRequest{Keys: a.Uint32()},
					&grpcframer.StreamerRequest{},
					&grpcframer.StreamerRequest{Keys: b.Uint32()},
				)
				// A client advances its keys only on a request that names keys.
				dec := newClientCodec(ctx, a)
				Expect(dec.Update(ctx, b)).To(Succeed())
				first := MustSucceed(dec.Decode(res[0].Buffer))
				Expect(channel.Keys(first.KeysSlice())).To(Equal(a))
				second := MustSucceed(dec.Decode(res[1].Buffer))
				Expect(channel.Keys(second.KeysSlice())).To(Equal(b))
				Expect(
					SeriesAt(second, 0),
				).To(MatchSeriesData(telem.NewSeriesV[int64](2)))
			},
			SpecTimeout(10*time.Second),
		)

		It("Should keep the keys at a keep-alive that carries no total", func(
			ctx SpecContext,
		) {
			a := createVirtualChannel(ctx, telem.Int64T)
			b := createVirtualChannel(ctx, telem.Int64T)
			both := append(slices.Clone(a), b...)
			ofB := func(v int64) framer.StreamerResponse {
				return framer.StreamerResponse{
					Frame:   frame.NewMulti(b, []telem.Series{telem.NewSeriesV(v)}),
					Applied: 1,
				}
			}
			serve(
				transport.FrameStreamer,
				2,
				ofB(2),
				framer.StreamerResponse{KeepAlive: true},
				ofB(3),
			)
			res := exchange(
				MustSucceed(client.Exec(ctx)),
				3,
				&grpcframer.StreamerRequest{Keys: a.Uint32()},
				&grpcframer.StreamerRequest{Keys: both.Uint32()},
			)
			Expect(res[1].Buffer).To(BeEmpty())
			dec := newClientCodec(ctx, a)
			Expect(dec.Update(ctx, both)).To(Succeed())
			first := MustSucceed(dec.Decode(res[0].Buffer))
			Expect(channel.Keys(first.KeysSlice())).To(Equal(b))
			third := MustSucceed(dec.Decode(res[2].Buffer))
			Expect(channel.Keys(third.KeysSlice())).To(Equal(b))
			Expect(SeriesAt(third, 0)).To(MatchSeriesData(telem.NewSeriesV[int64](3)))
		}, SpecTimeout(10*time.Second))

		It("Should send a protobuf frame before a request names keys", func(
			ctx SpecContext,
		) {
			keys := createVirtualChannel(ctx, telem.Int64T)
			serve(transport.FrameStreamer, 1, framer.StreamerResponse{
				Frame: frame.NewMulti(
					keys,
					[]telem.Series{telem.NewSeriesV[int64](7, 8, 9)},
				),
			})
			res := exchange(
				MustSucceed(client.Exec(ctx)),
				1,
				&grpcframer.StreamerRequest{},
			)[0]
			Expect(res.Buffer).To(BeEmpty())
			fr := MustSucceed(telempb.FrameFromPB[channel.Key](res.Frame))
			Expect(fr.KeysSlice()).To(Equal([]channel.Key(keys)))
			Expect(
				SeriesAt(fr, 0),
			).To(MatchSeriesData(telem.NewSeriesV[int64](7, 8, 9)))
		})

		It("Should receive a request for an ack", func(ctx SpecContext) {
			requests, _ := serve(transport.FrameStreamer, 1)
			exchange(
				MustSucceed(client.Exec(ctx)),
				0,
				&grpcframer.StreamerRequest{AckRequested: true},
			)
			var req framer.StreamerRequest
			Eventually(requests).Should(Receive(&req))
			Expect(req.AckRequested).To(BeTrue())
		})

		It("Should receive the untimed keys of a request", func(ctx SpecContext) {
			timed := createVirtualChannel(ctx, telem.Int64T)
			untimed := createVirtualChannel(ctx, telem.Int64T)
			requests, _ := serve(transport.FrameStreamer, 1)
			exchange(
				MustSucceed(client.Exec(ctx)),
				0,
				&grpcframer.StreamerRequest{
					Keys:        append(timed, untimed...).Uint32(),
					UntimedKeys: untimed.Uint32(),
				},
			)
			var req framer.StreamerRequest
			Eventually(requests).Should(Receive(&req))
			Expect(req.UntimedKeys).To(Equal(untimed))
		})

		It("Should receive a request for missed markers", func(ctx SpecContext) {
			requests, _ := serve(transport.FrameStreamer, 1)
			exchange(
				MustSucceed(client.Exec(ctx)),
				0,
				&grpcframer.StreamerRequest{MissedRequested: true},
			)
			var req framer.StreamerRequest
			Eventually(requests).Should(Receive(&req))
			Expect(req.MissedRequested).To(BeTrue())
		})

		DescribeTable(
			"Should send an ack",
			func(ctx SpecContext, keyed bool) {
				var req grpcframer.StreamerRequest
				if keyed {
					req.Keys = createVirtualChannel(ctx, telem.Int64T).Uint32()
				}
				serve(transport.FrameStreamer, 1, framer.StreamerResponse{Ack: true})
				res := exchange(MustSucceed(client.Exec(ctx)), 1, &req)[0]
				Expect(res.Ack).To(BeTrue())
			},
			Entry("through the protobuf frame", false),
			Entry("through the codec", true),
		)

		DescribeTable(
			"Should send a missed marker",
			func(ctx SpecContext, keyed bool) {
				var req grpcframer.StreamerRequest
				if keyed {
					req.Keys = createVirtualChannel(ctx, telem.Int64T).Uint32()
				}
				serve(transport.FrameStreamer, 1, framer.StreamerResponse{Missed: true})
				res := exchange(MustSucceed(client.Exec(ctx)), 1, &req)[0]
				Expect(res.Missed).To(BeTrue())
			},
			Entry("through the protobuf frame", false),
			Entry("through the codec", true),
		)
	})
})
