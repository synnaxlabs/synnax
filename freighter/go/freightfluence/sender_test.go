// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package freightfluence_test

import (
	"context"
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/freighter/freightfluence"
	"github.com/synnaxlabs/freighter/testutil"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/signal"
	. "github.com/synnaxlabs/x/testutil"
)

type errSenderCloser struct {
	sendErr error
}

func (e *errSenderCloser) Send(_ int) error { return e.sendErr }
func (e *errSenderCloser) CloseSend() error { return nil }

var _ = Describe("Sender", func() {
	var net *testutil.Network[int, int]
	BeforeEach(func() {
		net = testutil.NewNetwork[int, int]()
	})
	Context("Single Stream", func() {
		var (
			server         freighter.StreamServer[int, int]
			client         freighter.StreamClient[int, int]
			receiverStream *confluence.Stream[int]
			senderStream   *confluence.Stream[int]
		)
		BeforeEach(func() {
			server = net.StreamServer("", 10)
			client = net.StreamClient()
			receiverStream = confluence.NewStream[int](0)
			senderStream = confluence.NewStream[int](0)
			localReceiverStream := receiverStream
			server.BindHandler(
				func(ctx context.Context, server freighter.ServerStream[int, int]) error {
					sCtx, cancel := signal.WithCancel(ctx)
					defer cancel()
					receiver := &freightfluence.Receiver[int]{}
					receiver.Receiver = server
					receiver.OutTo(localReceiverStream)
					receiver.Flow(sCtx, confluence.CloseOutputInletsOnExit())
					return sCtx.Wait()
				},
			)
		})
		Describe("Sender", func() {
			It("Should operate correctly", func(ctx SpecContext) {
				sCtx, cancel := signal.WithCancel(ctx)
				stream := MustSucceed(client.Stream(sCtx, "localhost:0"))
				sender := &freightfluence.Sender[int]{Sender: stream}
				sender.InFrom(senderStream)
				sender.Flow(sCtx)
				senderStream.Inlet() <- 1
				Eventually(receiverStream.Outlet()).Should(Receive(Equal(1)))
				senderStream.Inlet() <- 2
				Eventually(receiverStream.Outlet()).Should(Receive(Equal(2)))
				cancel()
				Expect(sCtx.Wait()).To(MatchError(context.Canceled))
				Eventually(receiverStream.Outlet()).Should(BeClosed())
			})
		})
		Describe("Sender KeepAlive", func() {
			It(
				"Should emit keep-alives on the configured cadence",
				func(ctx SpecContext) {
					sCtx, cancel := signal.WithCancel(ctx)
					defer cancel()
					stream := MustSucceed(client.Stream(sCtx, "localhost:0"))
					sender := &freightfluence.Sender[int]{
						Sender:            stream,
						KeepAliveInterval: 5 * time.Millisecond,
						NewKeepAlive:      func() int { return -1 },
					}
					sender.InFrom(senderStream)
					sender.Flow(sCtx)
					Eventually(receiverStream.Outlet()).Should(Receive(Equal(-1)))
					Eventually(receiverStream.Outlet()).Should(Receive(Equal(-1)))
				},
			)
			It(
				"Should keep delivering data between keep-alives",
				func(ctx SpecContext) {
					sCtx, cancel := signal.WithCancel(ctx)
					defer cancel()
					stream := MustSucceed(client.Stream(sCtx, "localhost:0"))
					sender := &freightfluence.Sender[int]{
						Sender:            stream,
						KeepAliveInterval: 5 * time.Millisecond,
						NewKeepAlive:      func() int { return -1 },
					}
					sender.InFrom(senderStream)
					sender.Flow(sCtx)
					senderStream.Inlet() <- 1
					Eventually(receiverStream.Outlet()).Should(Receive(Equal(1)))
				},
			)
			It("Should not emit keep-alives when disabled", func(ctx SpecContext) {
				sCtx, cancel := signal.WithCancel(ctx)
				defer cancel()
				stream := MustSucceed(client.Stream(sCtx, "localhost:0"))
				sender := &freightfluence.Sender[int]{Sender: stream}
				sender.InFrom(senderStream)
				sender.Flow(sCtx)
				Consistently(receiverStream.Outlet()).ShouldNot(Receive())
			})
			It(
				"Should fail loud when the interval is set without a constructor",
				func(ctx SpecContext) {
					sCtx, cancel := signal.WithCancel(ctx)
					defer cancel()
					stream := MustSucceed(client.Stream(sCtx, "localhost:0"))
					sender := &freightfluence.Sender[int]{
						Sender:            stream,
						KeepAliveInterval: 5 * time.Millisecond,
					}
					sender.InFrom(senderStream)
					sender.Flow(sCtx)
					Expect(sCtx.Wait()).To(MatchError(ContainSubstring(
						"keep-alive interval set without a message constructor",
					)))
				},
			)
			It(
				"Should not treat ErrStreamClosed on a keep-alive as a routine failure",
				func(ctx SpecContext) {
					sCtx, cancel := signal.WithCancel(ctx)
					defer cancel()
					sender := &freightfluence.Sender[int]{
						Sender: &errSenderCloser{
							sendErr: freighter.ErrStreamClosed,
						},
						KeepAliveInterval: 5 * time.Millisecond,
						NewKeepAlive:      func() int { return -1 },
					}
					sender.InFrom(confluence.NewStream[int](1))
					sender.Flow(sCtx, confluence.CancelOnFail())
					Expect(sCtx.Wait()).To(MatchError(context.Canceled))
				},
			)
		})
		Describe("TransformSender", func() {
			It("Should transform values before sending them", func(ctx SpecContext) {
				sCtx, cancel := signal.WithCancel(ctx)
				stream := MustSucceed(client.Stream(sCtx, "localhost:0"))
				sender := &freightfluence.TransformSender[int, int]{}
				sender.Sender = stream
				sender.Transform = func(ctx context.Context, v int) (int, bool, error) {
					return v * 2, true, nil
				}
				sender.InFrom(senderStream)
				sender.Flow(sCtx)
				senderStream.Inlet() <- 1
				Eventually(receiverStream.Outlet()).Should(Receive(Equal(2)))
				cancel()
				Expect(sCtx.Wait()).To(MatchError(context.Canceled))
				Eventually(receiverStream.Outlet()).Should(BeClosed())
			})
			It(
				"Should exit when the transform returns an error",
				func(ctx SpecContext) {
					sCtx, cancel := signal.WithCancel(ctx)
					defer cancel()
					stream := MustSucceed(client.Stream(sCtx, "localhost:0"))
					sender := &freightfluence.TransformSender[int, int]{}
					sender.Sender = stream
					sender.Transform = func(ctx context.Context, v int) (int, bool, error) {
						return v * 2, true, errors.New("error")
					}
					sender.InFrom(senderStream)
					sender.Flow(sCtx)
					senderStream.Inlet() <- 1
					Expect(sCtx.Wait()).To(MatchError("error"))
				},
			)
		})
	})
	Context("Stream Closure", func() {
		Describe("Sender", func() {
			It(
				"Should not treat ErrStreamClosed as a routine failure",
				func(ctx SpecContext) {
					sCtx, cancel := signal.WithCancel(ctx)
					defer cancel()
					mockSender := &errSenderCloser{sendErr: freighter.ErrStreamClosed}
					sender := &freightfluence.Sender[int]{Sender: mockSender}
					inputStream := confluence.NewStream[int](1)
					sender.InFrom(inputStream)
					sender.Flow(sCtx, confluence.CancelOnFail())
					inputStream.Inlet() <- 1
					Expect(sCtx.Wait()).To(MatchError(context.Canceled))
				},
			)
		})
		Describe("TransformSender", func() {
			It(
				"Should not treat ErrStreamClosed as a routine failure",
				func(ctx SpecContext) {
					sCtx, cancel := signal.WithCancel(ctx)
					defer cancel()
					mockSender := &errSenderCloser{sendErr: freighter.ErrStreamClosed}
					sender := &freightfluence.TransformSender[int, int]{
						Sender:    mockSender,
						Transform: func(_ context.Context, v int) (int, bool, error) { return v, true, nil },
					}
					inputStream := confluence.NewStream[int](1)
					sender.InFrom(inputStream)
					sender.Flow(sCtx, confluence.CancelOnFail())
					inputStream.Inlet() <- 1
					Expect(sCtx.Wait()).To(MatchError(context.Canceled))
				},
			)
		})
	})
	Context("Multiple Streams", func() {
		const nStreams = 5
		var (
			sCtx            signal.Context
			cancel          context.CancelFunc
			senderStream    *confluence.Stream[int]
			receiverStreams map[string]*confluence.Stream[int]
			clientSender    freightfluence.MapTargetedSender[int]
		)
		BeforeEach(func() {
			sCtx, cancel = signal.WithCancel(context.Background())
			senderStream = confluence.NewStream[int](nStreams)
			clientTransport := net.StreamClient(1)
			clientSender = make(
				map[string]freighter.StreamSenderCloser[int],
				nStreams,
			)
			receiverStreams = make(
				map[string]*confluence.Stream[int],
				nStreams,
			)
			for range nStreams {
				stream := net.StreamServer("", 1)
				receiverStream := confluence.NewStream[int](1)
				stream.BindHandler(
					func(ctx context.Context, serverStream freighter.ServerStream[int, int]) error {
						serverCtx, cancel := signal.WithCancel(ctx)
						defer cancel()
						receiver := &freightfluence.Receiver[int]{
							Receiver: serverStream,
						}
						receiver.OutTo(receiverStream)
						receiver.Flow(serverCtx, confluence.CloseOutputInletsOnExit())
						return serverCtx.Wait()
					},
				)
				clientSender[stream.Address()] = MustSucceed(
					clientTransport.Stream(sCtx, stream.Address()),
				)
				receiverStreams[stream.Address()] = receiverStream
			}
		})
		AfterEach(func() { cancel() })
		Describe("MapTargetedSender", func() {
			It("Should return an error when no sender exists at the target", func(
				ctx SpecContext,
			) {
				Expect(clientSender.Send(ctx, "localhost:99", 1)).
					To(MatchError(ContainSubstring("target localhost:99 not found")))
			})
		})
		Describe("BatchSwitchSender", func() {
			It("Should route values to the correct stream", func() {
				sender := &freightfluence.BatchSwitchSender[int, int]{}
				sender.Senders = clientSender
				sender.Switch = func(ctx context.Context, v int, o map[string]int) error {
					addr := fmt.Sprintf("localhost:%v", v)
					o[addr] = v
					addr2 := fmt.Sprintf("localhost:%v", v+1)
					o[addr2] = v + 1
					return nil
				}
				sender.InFrom(senderStream)
				sender.Flow(sCtx)
				senderStream.Inlet() <- 2
				Eventually(receiverStreams["localhost:2"].Outlet()).
					Should(Receive(Equal(2)))
				Eventually(receiverStreams["localhost:3"].Outlet()).
					Should(Receive(Equal(3)))
				senderStream.Close()
				Expect(sCtx.Wait()).To(Succeed())
			})
			It("Should send each value only to the targets of its own batch", func() {
				sender := &freightfluence.BatchSwitchSender[int, int]{}
				sender.Senders = clientSender
				sender.Switch = func(ctx context.Context, v int, o map[string]int) error {
					o[fmt.Sprintf("localhost:%v", v)] = v
					return nil
				}
				sender.InFrom(senderStream)
				sender.Flow(sCtx)
				senderStream.Inlet() <- 1
				Eventually(receiverStreams["localhost:1"].Outlet()).
					Should(Receive(Equal(1)))
				senderStream.Inlet() <- 2
				Eventually(receiverStreams["localhost:2"].Outlet()).
					Should(Receive(Equal(2)))
				Consistently(receiverStreams["localhost:1"].Outlet()).
					WithTimeout(50 * time.Millisecond).
					ShouldNot(Receive())
				senderStream.Close()
				Expect(sCtx.Wait()).To(Succeed())
			})
		})
		It("Should exit when the context is canceled", func() {
			sender := &freightfluence.BatchSwitchSender[int, int]{}
			sender.Senders = clientSender
			sender.Switch = func(ctx context.Context, v int, o map[string]int) error {
				addr := fmt.Sprintf("localhost:%v", v)
				o[addr] = v
				return nil
			}
			sender.InFrom(senderStream)
			sender.Flow(sCtx)
			senderStream.Inlet() <- 2
			cancel()
			Expect(sCtx.Wait()).To(MatchError(context.Canceled))
		})
		It("Should exit when the switch returns an error", func() {
			sender := &freightfluence.BatchSwitchSender[int, int]{}
			sender.Senders = clientSender
			sender.Switch = func(ctx context.Context, v int, o map[string]int) error {
				return errors.New("error")
			}
			sender.InFrom(senderStream)
			sender.Flow(sCtx)
			senderStream.Inlet() <- 2
			Expect(sCtx.Wait()).To(MatchError("error"))
		})
	})
})
