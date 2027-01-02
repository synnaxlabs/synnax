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
	"fmt"
	nethttp "net/http"
	"net/http/httptest"
	"sync/atomic"

	ws "github.com/gorilla/websocket"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/freighter/http"
	fhttptestutil "github.com/synnaxlabs/freighter/http/testutil"
	"github.com/synnaxlabs/gorp"
	apiframer "github.com/synnaxlabs/synnax/pkg/api/framer"
	distframer "github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/codec"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/transport/http/framer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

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

// recode encodes req with c and returns the error of c when it decodes the result.
func recode[RQ any](c *framer.Codec, req RQ) error {
	GinkgoHelper()
	encoded := MustSucceed(c.Encode(http.WSMessage[RQ]{
		Type:    http.WSMessageTypeData,
		Payload: req,
	}))
	var decoded http.WSMessage[RQ]
	return c.Decode(encoded, &decoded)
}

// keyUpdate returns the update of a streamer whose n-th request to name keys, all of
// type int64, named keys.
func keyUpdate(n int, keys channel.Keys) *distframer.StreamerKeyUpdate {
	dataTypes := make([]telem.DataType, len(keys))
	for i := range dataTypes {
		dataTypes[i] = telem.Int64T
	}
	return &distframer.StreamerKeyUpdate{Named: n, Keys: keys, DataTypes: dataTypes}
}

var _ = Describe("FramerCodec", func() {
	Describe("Frame Write Request", func() {
		It("Should encode and decode single channel int32", func(ctx SpecContext) {
			keys := channel.Keys{1}
			v := framer.NewCodec(
				ctx,
				codec.NewStatic(keys, []telem.DataType{"int32"}),
			)
			req := framer.WriterRequest{
				Command: apiframer.WriterCommandWrite,
				Frame: frame.NewMulti(
					keys,
					[]telem.Series{telem.NewSeriesV[int32](1, 2, 3)},
				),
			}
			msg := http.WSMessage[framer.WriterRequest]{Type: "data", Payload: req}
			encoded := MustSucceed(v.Encode(msg))
			Expect(encoded[0]).To(Equal(uint8(255)))
			var resMsg http.WSMessage[framer.WriterRequest]
			Expect(v.Decode(encoded, &resMsg)).To(Succeed())
			Expect(resMsg.Type).To(Equal(http.WSMessageTypeData))
			Expect(resMsg.Payload.Command).To(Equal(apiframer.WriterCommandWrite))
			Expect(resMsg.Payload.Frame.KeysSlice()).To(Equal([]channel.Key{1}))
			Expect(resMsg.Payload.Frame.Count()).To(Equal(1))
			Expect(
				SeriesAt(resMsg.Payload.Frame, 0),
			).To(MatchSeriesData(telem.NewSeriesV[int32](1, 2, 3)))
		})

		It("Should encode and decode multiple channels", func(ctx SpecContext) {
			keys := channel.Keys{1, 2, 3}
			v := framer.NewCodec(ctx, codec.NewStatic(
				keys,
				[]telem.DataType{"int32", "float32", "uint64"},
			))
			req := framer.WriterRequest{
				Command: apiframer.WriterCommandWrite,
				Frame: frame.NewMulti(keys, []telem.Series{
					telem.NewSeriesV[int32](1, 2),
					telem.NewSeriesV[float32](1.1, 2.2),
					telem.NewSeriesV[uint64](100, 200),
				}),
			}
			msg := http.WSMessage[framer.WriterRequest]{Type: "data", Payload: req}
			encoded := MustSucceed(v.Encode(msg))
			Expect(encoded[0]).To(Equal(uint8(255)))
			var resMsg http.WSMessage[framer.WriterRequest]
			Expect(v.Decode(encoded, &resMsg)).To(Succeed())
			Expect(resMsg.Payload.Frame.KeysSlice()).To(Equal([]channel.Key{1, 2, 3}))
			Expect(resMsg.Payload.Frame.Count()).To(Equal(3))
			Expect(
				SeriesAt(resMsg.Payload.Frame, 0),
			).To(MatchSeriesData(telem.NewSeriesV[int32](1, 2)))
			Expect(
				SeriesAt(resMsg.Payload.Frame, 1),
			).To(MatchSeriesData(telem.NewSeriesV[float32](1.1, 2.2)))
			Expect(
				SeriesAt(resMsg.Payload.Frame, 2),
			).To(MatchSeriesData(telem.NewSeriesV[uint64](100, 200)))
		})

		It("Should decode an open command without resolving its keys", func(
			ctx SpecContext,
		) {
			keys := createVirtualChannels(ctx, 2)
			resolver := &countingResolver{ChannelResolver: apiChannelSvc}
			cdec := codec.NewDynamic(resolver)
			v := framer.NewCodec(ctx, cdec)
			req := framer.WriterRequest{
				Command: apiframer.WriterCommandOpen,
				Config: apiframer.WriterConfig{
					Keys:           keys,
					ControlSubject: testWriter,
				},
			}
			msg := http.WSMessage[framer.WriterRequest]{Type: "data", Payload: req}
			encoded := MustSucceed(v.Encode(msg))
			var resMsg http.WSMessage[framer.WriterRequest]
			Expect(v.Decode(encoded, &resMsg)).To(Succeed())
			Expect(cdec.Initialized()).To(BeTrue())
			Expect(resolver.calls.Load()).To(BeZero())
			Expect(resMsg.Payload.Command).To(Equal(apiframer.WriterCommandOpen))
			Expect(resMsg.Payload.Config.Keys).To(Equal(keys))
		})

		It("Should decode the time fields of an open command from JSON", func(
			ctx SpecContext,
		) {
			v := framer.NewCodec(ctx, codec.NewDynamic(apiChannelSvc))
			raw := fmt.Sprintf(
				`{"type":"data","payload":{"command":%d,"config":{"keys":[3,4,5],`+
					`"time_groups":[[3,4],[5]],"time_of":7,"arrival_timed":true}}}`,
				apiframer.WriterCommandOpen,
			)
			var msg http.WSMessage[framer.WriterRequest]
			Expect(v.Decode(append([]byte{254}, raw...), &msg)).To(Succeed())
			Expect(msg.Payload.Config.TimeGroups).To(Equal([]channel.Keys{{3, 4}, {5}}))
			Expect(msg.Payload.Config.TimeOf).To(Equal(channel.Key(7)))
			Expect(msg.Payload.Config.ArrivalTimed).To(BeTrue())
		})

		It("Should ignore a subject key and an owner that a client sends", func(
			ctx SpecContext,
		) {
			v := framer.NewCodec(ctx, codec.NewDynamic(apiChannelSvc))
			raw := fmt.Sprintf(
				`{"type":"data","payload":{"command":%d,"config":{"keys":[3],`+
					`"control_subject":{"key":"picked","name":"rig","group":3,`+
					`"owner":{"type":"user","key":"1"}}}}}`,
				apiframer.WriterCommandOpen,
			)
			var msg http.WSMessage[framer.WriterRequest]
			Expect(v.Decode(append([]byte{254}, raw...), &msg)).To(Succeed())
			Expect(msg.Payload.Config.ControlSubject).
				To(Equal(control.WriterSubject{Name: "rig", Group: 3}))
		})

		It("Should decode a write whose time is under the clock of a time group "+
			"after the open", func(ctx SpecContext) {
			keys := channel.Keys{1, 2}
			types := []telem.DataType{telem.Int64T, telem.Int64T}
			enc := framer.NewCodec(ctx, codec.NewStatic(keys, types))
			dec := framer.NewCodec(ctx, codec.NewStatic(keys, types))
			roundTrip := func(req framer.WriterRequest) framer.WriterRequest {
				GinkgoHelper()
				encoded := MustSucceed(enc.Encode(
					http.WSMessage[framer.WriterRequest]{Type: "data", Payload: req},
				))
				var msg http.WSMessage[framer.WriterRequest]
				Expect(dec.Decode(encoded, &msg)).To(Succeed())
				return msg.Payload
			}
			roundTrip(framer.WriterRequest{
				Command: apiframer.WriterCommandOpen,
				Config: apiframer.WriterConfig{
					Keys:       keys,
					TimeGroups: []channel.Keys{keys},
				},
			})
			stamps := telem.NewSeriesSecondsTSV(10, 11)
			stamps.Clock = 9
			a, b := telem.NewSeriesV[int64](1, 2), telem.NewSeriesV[int64](3, 4)
			a.Clock, b.Clock = 9, 9
			write := roundTrip(framer.WriterRequest{
				Command: apiframer.WriterCommandWrite,
				Frame: frame.NewMulti(
					channel.Keys{9, 1, 2},
					[]telem.Series{stamps, a, b},
				),
			})
			Expect(write.Frame.Get(9).Series).To(HaveLen(1))
			Expect(write.Frame.Get(9).Series[0].Data).To(Equal(stamps.Data))
			Expect(write.Frame.Get(1).Series[0].Clock).To(Equal(uint32(9)))
		})

		It("Should decode the time fields of a writer config from msgpack", func() {
			b := MustSucceed(msgpack.Codec.Encode(map[string]any{
				"keys":          []uint32{3, 4, 5},
				"time_groups":   [][]uint32{{3, 4}, {5}},
				"time_of":       7,
				"arrival_timed": true,
			}))
			var cfg apiframer.WriterConfig
			Expect(msgpack.Codec.Decode(b, &cfg)).To(Succeed())
			Expect(cfg.TimeGroups).To(Equal([]channel.Keys{{3, 4}, {5}}))
			Expect(cfg.TimeOf).To(Equal(channel.Key(7)))
			Expect(cfg.ArrivalTimed).To(BeTrue())
		})

		It("Should encode and decode open message", func(ctx SpecContext) {
			v := framer.NewCodec(ctx, codec.NewStatic(
				channel.Keys{1},
				[]telem.DataType{"int32"},
			))
			msg := http.WSMessage[framer.WriterRequest]{Type: http.WSMessageTypeOpen}
			encoded := MustSucceed(v.Encode(msg))
			var resMsg http.WSMessage[framer.WriterRequest]
			Expect(v.Decode(encoded, &resMsg)).To(Succeed())
			Expect(resMsg.Type).To(Equal(http.WSMessageTypeOpen))
		})

		It("Should encode and decode close message", func(ctx SpecContext) {
			v := framer.NewCodec(ctx, codec.NewStatic(
				channel.Keys{1},
				[]telem.DataType{"int32"},
			))
			msg := http.WSMessage[framer.WriterRequest]{Type: http.WSMessageTypeClose}
			encoded := MustSucceed(v.Encode(msg))
			var resMsg http.WSMessage[framer.WriterRequest]
			Expect(v.Decode(encoded, &resMsg)).To(Succeed())
			Expect(resMsg.Type).To(Equal(http.WSMessageTypeClose))
		})
	})

	DescribeTable("Should reject a request with more keys than the limit", func(
		ctx SpecContext, decode func(*framer.Codec, channel.Keys) error,
	) {
		c := framer.NewCodec(ctx, codec.NewDynamic(
			&lookupCounter{},
			codec.WithDecodeLimit(2*codec.SeriesOverhead),
		))
		Expect(decode(c, channel.Keys{1, 2, 3})).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("3 channel keys are more than the limit of 2")),
		))
	},
		Entry("in a writer open", func(c *framer.Codec, keys channel.Keys) error {
			return recode(c, framer.WriterRequest{
				Command: apiframer.WriterCommandOpen,
				Config:  apiframer.WriterConfig{Keys: keys, ControlSubject: testWriter},
			})
		}),
		Entry("in an iterator open", func(c *framer.Codec, keys channel.Keys) error {
			return recode(c, framer.IteratorRequest{Keys: keys})
		}),
		Entry("in a streamer open", func(c *framer.Codec, keys channel.Keys) error {
			return recode(c, framer.StreamerRequest{Keys: keys})
		}),
		Entry("in a streamer update", func(c *framer.Codec, keys channel.Keys) error {
			Expect(recode(c, framer.StreamerRequest{})).To(Succeed())
			return recode(c, framer.StreamerRequest{Keys: keys})
		}),
	)

	Describe("WithCodec", func() {
		It("Should reject a write larger than the router's message limit", func(
			ctx SpecContext,
		) {
			ch := channel.Channel{
				Handle:   UniqueChannelName(),
				DataType: telem.BooleanT,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			router := MustSucceed(http.NewRouter(http.RouterConfig{
				Errors:                 errors.NewCodec(),
				StreamMessageSizeLimit: 1 << 10,
			}))
			server := router.NewStreamServer[framer.WriterRequest, framer.WriterResponse](
				"/write",
				framer.WithCodec(apiChannelSvc, router.StreamMessageSizeLimit()),
			)
			received := make(chan error, 3)
			server.BindHandler(func(
				_ context.Context,
				stream freighter.ServerStream[framer.WriterRequest, framer.WriterResponse],
			) error {
				for {
					if _, err := stream.Receive(); err != nil {
						received <- err
						return err
					}
					received <- nil
				}
			})
			StartRun(router.Run)
			srv := httptest.NewServer(router)
			DeferCleanup(srv.Close)
			headers := nethttp.Header{}
			headers.Set("Content-Type", "application/vnd.synnax.frame")
			conn, _ := MustSucceed2(fhttptestutil.Dial(
				ctx,
				&ws.Dialer{},
				"ws://"+srv.Listener.Addr().String()+"/write",
				headers,
			))
			DeferCleanup(func() { Expect(conn.Close()).To(Succeed()) })
			encoder := framer.NewCodec(ctx, codec.NewStatic(
				channel.Keys{ch.Key()},
				[]telem.DataType{telem.BooleanT},
			))
			send := func(req framer.WriterRequest) {
				GinkgoHelper()
				msg := MustSucceed(encoder.Encode(
					http.WSMessage[framer.WriterRequest]{Type: "data", Payload: req},
				))
				Expect(conn.WriteMessage(ws.BinaryMessage, msg)).To(Succeed())
			}
			write := func(samples int) framer.WriterRequest {
				return framer.WriterRequest{
					Command: apiframer.WriterCommandWrite,
					Frame: frame.NewUnary(ch.Key(), telem.Series{
						DataType: telem.BooleanT,
						Data:     make([]byte, samples),
					}),
				}
			}
			send(framer.WriterRequest{
				Command: apiframer.WriterCommandOpen,
				Config: apiframer.WriterConfig{
					Keys:           channel.Keys{ch.Key()},
					ControlSubject: testWriter,
				},
			})
			Eventually(received).Should(Receive(BeNil()))
			fits := int(router.StreamMessageSizeLimit() - codec.SeriesOverhead)
			send(write(fits))
			Eventually(received).Should(Receive(BeNil()))
			send(write(fits + 1))
			var err error
			Eventually(received).Should(Receive(&err))
			Expect(err).To(MatchError(validate.ErrValidation))
			Expect(err).To(MatchError(ContainSubstring("limit of 1024 bytes")))
		})
	})

	Describe("Frame Writer Response", func() {
		It("Should encode and decode response", func(ctx SpecContext) {
			v := framer.NewCodec(ctx, codec.NewStatic(
				channel.Keys{1},
				[]telem.DataType{"int32"},
			))
			res := framer.WriterResponse{
				Command:    apiframer.WriterCommandWrite,
				Authorized: true,
			}
			msg := http.WSMessage[framer.WriterResponse]{
				Type:    http.WSMessageTypeData,
				Payload: res,
			}
			encoded := MustSucceed(v.Encode(msg))
			var resMsg http.WSMessage[framer.WriterResponse]
			Expect(v.Decode(encoded, &resMsg)).To(Succeed())
			Expect(resMsg.Type).To(Equal(http.WSMessageTypeData))
			Expect(resMsg.Payload.Command).To(Equal(apiframer.WriterCommandWrite))
			Expect(resMsg.Payload.Authorized).To(BeTrue())
		})
	})

	Describe("Frame Streamer Request", func() {
		It("Should encode and decode request", func(ctx SpecContext) {
			keys := createVirtualChannels(ctx, 2)
			cdec := codec.NewDynamic(apiChannelSvc)
			v := framer.NewCodec(ctx, cdec)
			req := framer.StreamerRequest{Keys: keys}
			msg := http.WSMessage[framer.StreamerRequest]{Type: "data", Payload: req}
			encoded := MustSucceed(v.Encode(msg))
			var resMsg http.WSMessage[framer.StreamerRequest]
			Expect(v.Decode(encoded, &resMsg)).To(Succeed())
			Expect(resMsg.Type).To(Equal(http.WSMessageTypeData))
			Expect(resMsg.Payload.Keys).To(Equal(keys))
		})

		It(
			"Should not call Update when the request has no keys",
			func(ctx SpecContext) {
				cdec := codec.NewDynamic(apiChannelSvc)
				v := framer.NewCodec(ctx, cdec)
				msg := http.WSMessage[framer.StreamerRequest]{
					Type:    "data",
					Payload: framer.StreamerRequest{},
				}
				encoded := MustSucceed(v.Encode(msg))
				var resMsg http.WSMessage[framer.StreamerRequest]
				Expect(v.Decode(encoded, &resMsg)).To(Succeed())
				Expect(cdec.Initialized()).To(BeFalse())
			},
		)

		It(
			"Should preserve the existing codec state when a later request has no keys",
			func(ctx SpecContext) {
				keys := createVirtualChannels(ctx, 1)
				cdec := codec.NewDynamic(apiChannelSvc)
				Expect(cdec.Update(ctx, keys)).To(Succeed())
				v := framer.NewCodec(ctx, cdec)

				emptyMsg := http.WSMessage[framer.StreamerRequest]{
					Type:    "data",
					Payload: framer.StreamerRequest{},
				}
				encoded := MustSucceed(v.Encode(emptyMsg))
				var decoded http.WSMessage[framer.StreamerRequest]
				Expect(v.Decode(encoded, &decoded)).To(Succeed())

				res := framer.StreamerResponse{
					Frame: frame.NewMulti(
						keys,
						[]telem.Series{telem.NewSeriesV[int64](7, 8, 9)},
					),
				}
				resMsg := http.WSMessage[framer.StreamerResponse]{
					Type:    "data",
					Payload: res,
				}
				resEncoded := MustSucceed(v.Encode(resMsg))
				Expect(resEncoded[0]).To(Equal(uint8(255)))
				var resDecoded http.WSMessage[framer.StreamerResponse]
				Expect(v.Decode(resEncoded, &resDecoded)).To(Succeed())
				Expect(SeriesAt(resDecoded.Payload.Frame, 0)).
					To(MatchSeriesData(telem.NewSeriesV[int64](7, 8, 9)))
			},
		)
	})

	Describe("Frame Stream Request", func() {
		It(
			"Should resolve the data types of the keys of each request after the open",
			func(
				ctx SpecContext,
			) {
				keys := createVirtualChannels(ctx, 2)
				server := framer.NewCodec(ctx, codec.NewDynamic(apiChannelSvc))
				decode := func(keys channel.Keys) framer.StreamerRequest {
					GinkgoHelper()
					encoded := MustSucceed(
						server.Encode(http.WSMessage[framer.StreamerRequest]{
							Type:    http.WSMessageTypeData,
							Payload: framer.StreamerRequest{Keys: keys},
						}),
					)
					var req http.WSMessage[framer.StreamerRequest]
					Expect(server.Decode(encoded, &req)).To(Succeed())
					return req.Payload
				}
				Expect(decode(keys).DataTypes).To(BeEmpty())
				Expect(decode(keys).DataTypes).To(Equal(
					[]telem.DataType{telem.Int64T, telem.Int64T},
				))
				Expect(decode(channel.Keys{}).DataTypes).To(BeEmpty())
			},
		)
	})

	Describe("Frame Stream Response", func() {
		It(
			"Should encode the frames after a later request's KeyUpdate under its keys",
			func(
				ctx SpecContext,
			) {
				both := createVirtualChannels(ctx, 2)
				a, b := both[:1], both[1:]
				server := framer.NewCodec(ctx, codec.NewDynamic(apiChannelSvc))
				for _, keys := range []channel.Keys{a, both} {
					encoded := MustSucceed(
						server.Encode(http.WSMessage[framer.StreamerRequest]{
							Type:    http.WSMessageTypeData,
							Payload: framer.StreamerRequest{Keys: keys},
						}),
					)
					var req http.WSMessage[framer.StreamerRequest]
					Expect(server.Decode(encoded, &req)).To(Succeed())
				}
				clientFrames := codec.NewDynamic(apiChannelSvc)
				Expect(clientFrames.Update(ctx, a)).To(Succeed())
				Expect(clientFrames.Update(ctx, both)).To(Succeed())
				client := framer.NewCodec(ctx, clientFrames)
				roundTrip := func(res framer.StreamerResponse) framer.StreamerResponse {
					GinkgoHelper()
					encoded := MustSucceed(
						server.Encode(http.WSMessage[framer.StreamerResponse]{
							Type:    http.WSMessageTypeData,
							Payload: res,
						}),
					)
					var msg http.WSMessage[framer.StreamerResponse]
					Expect(client.Decode(encoded, &msg)).To(Succeed())
					return msg.Payload
				}
				first := roundTrip(framer.StreamerResponse{
					Frame: frame.NewMulti(
						a,
						[]telem.Series{telem.NewSeriesV[int64](1)},
					),
				})
				Expect(channel.Keys(first.Frame.KeysSlice())).To(Equal(a))
				second := roundTrip(framer.StreamerResponse{
					Frame: frame.NewMulti(
						b,
						[]telem.Series{telem.NewSeriesV[int64](2)},
					),
					KeyUpdate: keyUpdate(1, both),
				})
				Expect(channel.Keys(second.Frame.KeysSlice())).To(Equal(b))
				Expect(
					SeriesAt(second.Frame, 0),
				).To(MatchSeriesData(telem.NewSeriesV[int64](2)))
			},
		)

		It("Should keep the keys at a keep-alive that carries no total", func(
			ctx SpecContext,
		) {
			both := createVirtualChannels(ctx, 2)
			a, b := both[:1], both[1:]
			server := framer.NewCodec(ctx, codec.NewDynamic(apiChannelSvc))
			for _, keys := range []channel.Keys{a, both} {
				encoded := MustSucceed(
					server.Encode(http.WSMessage[framer.StreamerRequest]{
						Type:    http.WSMessageTypeData,
						Payload: framer.StreamerRequest{Keys: keys},
					}),
				)
				var req http.WSMessage[framer.StreamerRequest]
				Expect(server.Decode(encoded, &req)).To(Succeed())
			}
			clientFrames := codec.NewDynamic(apiChannelSvc)
			Expect(clientFrames.Update(ctx, a)).To(Succeed())
			Expect(clientFrames.Update(ctx, both)).To(Succeed())
			client := framer.NewCodec(ctx, clientFrames)
			roundTrip := func(res framer.StreamerResponse) framer.StreamerResponse {
				GinkgoHelper()
				encoded := MustSucceed(
					server.Encode(http.WSMessage[framer.StreamerResponse]{
						Type:    http.WSMessageTypeData,
						Payload: res,
					}),
				)
				var msg http.WSMessage[framer.StreamerResponse]
				Expect(client.Decode(encoded, &msg)).To(Succeed())
				return msg.Payload
			}
			ofB := func(v int64) framer.StreamerResponse {
				return framer.StreamerResponse{
					Frame:     frame.NewMulti(b, []telem.Series{telem.NewSeriesV(v)}),
					KeyUpdate: keyUpdate(1, both),
				}
			}
			Expect(channel.Keys(roundTrip(ofB(2)).Frame.KeysSlice())).To(Equal(b))
			Expect(roundTrip(framer.StreamerResponse{KeepAlive: true}).KeepAlive).
				To(BeTrue())
			third := roundTrip(ofB(3))
			Expect(channel.Keys(third.Frame.KeysSlice())).To(Equal(b))
			Expect(
				SeriesAt(third.Frame, 0),
			).To(MatchSeriesData(telem.NewSeriesV[int64](3)))
		})

		It(
			"Should keep the keys of the frames at the KeyUpdate of an empty request",
			func(ctx SpecContext) {
				channels := []channel.Channel{
					{
						Handle:   UniqueChannelName(),
						DataType: telem.Int64T,
						Virtual:  true,
					},
					{
						Handle:   UniqueChannelName(),
						DataType: telem.Int64T,
						Virtual:  true,
					},
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).CreateMany(ctx, &channels)
				})).To(Succeed())
				both := channel.KeysFromChannels(channels)
				a, b := both[:1], both[1:]
				server := framer.NewCodec(ctx, codec.NewDynamic(apiChannelSvc))
				for _, keys := range []channel.Keys{a, {}, b} {
					encoded := MustSucceed(
						server.Encode(http.WSMessage[framer.StreamerRequest]{
							Type:    http.WSMessageTypeData,
							Payload: framer.StreamerRequest{Keys: keys},
						}),
					)
					var req http.WSMessage[framer.StreamerRequest]
					Expect(server.Decode(encoded, &req)).To(Succeed())
				}
				// A client advances its keys only on a request that names keys.
				clientFrames := codec.NewDynamic(apiChannelSvc)
				Expect(clientFrames.Update(ctx, a)).To(Succeed())
				Expect(clientFrames.Update(ctx, b)).To(Succeed())
				client := framer.NewCodec(ctx, clientFrames)
				roundTrip := func(res framer.StreamerResponse) framer.StreamerResponse {
					GinkgoHelper()
					encoded := MustSucceed(
						server.Encode(http.WSMessage[framer.StreamerResponse]{
							Type:    http.WSMessageTypeData,
							Payload: res,
						}),
					)
					var msg http.WSMessage[framer.StreamerResponse]
					Expect(client.Decode(encoded, &msg)).To(Succeed())
					return msg.Payload
				}
				first := roundTrip(framer.StreamerResponse{
					Frame: frame.NewMulti(
						a,
						[]telem.Series{telem.NewSeriesV[int64](1)},
					),
					KeyUpdate: &distframer.StreamerKeyUpdate{},
				})
				Expect(channel.Keys(first.Frame.KeysSlice())).To(Equal(a))
				second := roundTrip(framer.StreamerResponse{
					Frame: frame.NewMulti(
						b,
						[]telem.Series{telem.NewSeriesV[int64](2)},
					),
					KeyUpdate: keyUpdate(1, b),
				})
				Expect(channel.Keys(second.Frame.KeysSlice())).To(Equal(b))
				Expect(
					SeriesAt(second.Frame, 0),
				).To(MatchSeriesData(telem.NewSeriesV[int64](2)))
			},
		)

		It("Should JSON-encode a missed marker", func(ctx SpecContext) {
			v := framer.NewCodec(
				ctx,
				codec.NewStatic(channel.Keys{1}, []telem.DataType{"int32"}),
			)
			msg := http.WSMessage[framer.StreamerResponse]{
				Type: "data",
				Payload: framer.StreamerResponse{
					Missed: true,
					MissedRanges: map[channel.Key]telem.TimeRange{
						1: {Start: 10, End: 20},
					},
				},
			}
			encoded := MustSucceed(v.Encode(msg))
			Expect(encoded[0]).To(Equal(uint8(254)))
			Expect(string(encoded)).To(ContainSubstring(
				`"missed_ranges":{"1":{"start":"10","end":"20"}}`,
			))
			var resMsg http.WSMessage[framer.StreamerResponse]
			Expect(v.Decode(encoded, &resMsg)).To(Succeed())
			Expect(resMsg.Payload.Missed).To(BeTrue())
			Expect(resMsg.Payload.MissedRanges).To(Equal(
				map[channel.Key]telem.TimeRange{1: {Start: 10, End: 20}},
			))
			Expect(resMsg.Payload.Frame.Empty()).To(BeTrue())
		})

		It("Should encode and decode single channel int32", func(ctx SpecContext) {
			keys := channel.Keys{1}
			v := framer.NewCodec(
				ctx,
				codec.NewStatic(keys, []telem.DataType{"int32"}),
			)
			res := framer.StreamerResponse{
				Frame: frame.NewMulti(
					keys,
					[]telem.Series{telem.NewSeriesV[int32](1, 2, 3)},
				),
			}
			msg := http.WSMessage[framer.StreamerResponse]{Type: "data", Payload: res}
			encoded := MustSucceed(v.Encode(msg))
			Expect(encoded[0]).To(Equal(uint8(255)))
			var resMsg http.WSMessage[framer.StreamerResponse]
			Expect(v.Decode(encoded, &resMsg)).To(Succeed())
			Expect(resMsg.Type).To(Equal(http.WSMessageTypeData))
			Expect(resMsg.Payload.Frame.KeysSlice()).To(Equal([]channel.Key{1}))
			Expect(resMsg.Payload.Frame.Count()).To(Equal(1))
			Expect(
				SeriesAt(resMsg.Payload.Frame, 0),
			).To(MatchSeriesData(telem.NewSeriesV[int32](1, 2, 3)))
		})

		It("Should encode and decode multiple channels", func(ctx SpecContext) {
			keys := channel.Keys{1, 2}
			v := framer.NewCodec(ctx, codec.NewStatic(
				keys,
				[]telem.DataType{"float64", "int64"},
			))
			res := framer.StreamerResponse{
				Frame: frame.NewMulti(keys, []telem.Series{
					telem.NewSeriesV(1.5, 2.5, 3.5),
					telem.NewSeriesV[int64](1000, 2000, 3000),
				}),
			}
			msg := http.WSMessage[framer.StreamerResponse]{Type: "data", Payload: res}
			encoded := MustSucceed(v.Encode(msg))
			var resMsg http.WSMessage[framer.StreamerResponse]
			Expect(v.Decode(encoded, &resMsg)).To(Succeed())
			Expect(resMsg.Payload.Frame.KeysSlice()).To(Equal([]channel.Key{1, 2}))
			Expect(resMsg.Payload.Frame.Count()).To(Equal(2))
			Expect(
				SeriesAt(resMsg.Payload.Frame, 0),
			).To(MatchSeriesData(telem.NewSeriesV(1.5, 2.5, 3.5)))
			Expect(
				SeriesAt(resMsg.Payload.Frame, 1),
			).To(MatchSeriesData(telem.NewSeriesV[int64](1000, 2000, 3000)))
		})
		It("Should encode and decode empty frame", func(ctx SpecContext) {
			v := framer.NewCodec(ctx, codec.NewStatic(
				channel.Keys{1},
				[]telem.DataType{"int32"},
			))
			res := framer.StreamerResponse{Frame: frame.Frame{}}
			msg := http.WSMessage[framer.StreamerResponse]{Type: "data", Payload: res}
			encoded := MustSucceed(v.Encode(msg))
			var resMsg http.WSMessage[framer.StreamerResponse]
			Expect(v.Decode(encoded, &resMsg)).To(Succeed())
			Expect(resMsg.Type).To(Equal(http.WSMessageTypeData))
			Expect(resMsg.Payload.Frame.Empty()).To(BeTrue())
		})

		It("Should encode and decode open message", func(ctx SpecContext) {
			v := framer.NewCodec(ctx, codec.NewStatic(
				channel.Keys{1},
				[]telem.DataType{"int32"},
			))
			msg := http.WSMessage[framer.StreamerResponse]{Type: http.WSMessageTypeOpen}
			encoded := MustSucceed(v.Encode(msg))
			var resMsg http.WSMessage[framer.StreamerResponse]
			Expect(v.Decode(encoded, &resMsg)).To(Succeed())
			Expect(resMsg.Type).To(Equal(http.WSMessageTypeOpen))
		})

		It("Should encode and decode close message", func(ctx SpecContext) {
			v := framer.NewCodec(ctx, codec.NewStatic(
				channel.Keys{1},
				[]telem.DataType{"int32"},
			))
			msg := http.WSMessage[framer.StreamerResponse]{
				Type: http.WSMessageTypeClose,
			}
			encoded := MustSucceed(v.Encode(msg))
			var resMsg http.WSMessage[framer.StreamerResponse]
			Expect(v.Decode(encoded, &resMsg)).To(Succeed())
			Expect(resMsg.Type).To(Equal(http.WSMessageTypeClose))
		})
	})

	Describe("Frame Iterator Request", func() {
		It(
			"Should encode and decode an open request and update the codec",
			func(ctx SpecContext) {
				keys := createVirtualChannels(ctx, 2)
				cdec := codec.NewDynamic(apiChannelSvc)
				v := framer.NewCodec(ctx, cdec)
				req := framer.IteratorRequest{Keys: keys}
				msg := http.WSMessage[framer.IteratorRequest]{
					Type:    "data",
					Payload: req,
				}
				encoded := MustSucceed(v.Encode(msg))
				var resMsg http.WSMessage[framer.IteratorRequest]
				Expect(v.Decode(encoded, &resMsg)).To(Succeed())
				Expect(cdec.Initialized()).To(BeTrue())
				Expect(resMsg.Type).To(Equal(http.WSMessageTypeData))
				Expect(resMsg.Payload.Keys).To(Equal(keys))
			},
		)

		It(
			"Should not call Update when the request has no keys",
			func(ctx SpecContext) {
				cdec := codec.NewStatic(channel.Keys{1}, []telem.DataType{"int32"})
				v := framer.NewCodec(ctx, cdec)
				req := framer.IteratorRequest{
					Command: apiframer.IteratorCommandNext,
					Span:    telem.Second,
				}
				msg := http.WSMessage[framer.IteratorRequest]{
					Type:    "data",
					Payload: req,
				}
				encoded := MustSucceed(v.Encode(msg))
				var resMsg http.WSMessage[framer.IteratorRequest]
				Expect(v.Decode(encoded, &resMsg)).To(Succeed())
				Expect(resMsg.Payload.Command).To(Equal(apiframer.IteratorCommandNext))
				Expect(resMsg.Payload.Span).To(Equal(telem.Second))
			},
		)
	})

	Describe("Frame Iterator Response", func() {
		It(
			"Should binary-encode a data variant response carrying a frame",
			func(ctx SpecContext) {
				keys := channel.Keys{1}
				v := framer.NewCodec(
					ctx,
					codec.NewStatic(keys, []telem.DataType{"int32"}),
				)
				res := framer.IteratorResponse{
					Variant: apiframer.IteratorResponseVariantData,
					Command: apiframer.IteratorCommandNext,
					Frame: frame.NewMulti(
						keys,
						[]telem.Series{telem.NewSeriesV[int32](1, 2, 3)},
					),
				}
				msg := http.WSMessage[framer.IteratorResponse]{
					Type:    "data",
					Payload: res,
				}
				encoded := MustSucceed(v.Encode(msg))
				Expect(encoded[0]).To(Equal(uint8(255)))
				var resMsg http.WSMessage[framer.IteratorResponse]
				Expect(v.Decode(encoded, &resMsg)).To(Succeed())
				Expect(resMsg.Type).To(Equal(http.WSMessageTypeData))
				Expect(
					resMsg.Payload.Variant,
				).To(Equal(apiframer.IteratorResponseVariantData))
				Expect(resMsg.Payload.Frame.KeysSlice()).To(Equal([]channel.Key{1}))
				Expect(
					SeriesAt(resMsg.Payload.Frame, 0),
				).To(MatchSeriesData(telem.NewSeriesV[int32](1, 2, 3)))
			},
		)

		It("Should JSON-encode an ack variant response", func(ctx SpecContext) {
			v := framer.NewCodec(ctx, codec.NewStatic(
				channel.Keys{1},
				[]telem.DataType{"int32"},
			))
			res := framer.IteratorResponse{
				Variant: apiframer.IteratorResponseVariantAck,
				Command: apiframer.IteratorCommandNext,
				Ack:     true,
				SeqNum:  42,
			}
			msg := http.WSMessage[framer.IteratorResponse]{Type: "data", Payload: res}
			encoded := MustSucceed(v.Encode(msg))
			Expect(encoded[0]).To(Equal(uint8(254)))
			var resMsg http.WSMessage[framer.IteratorResponse]
			Expect(v.Decode(encoded, &resMsg)).To(Succeed())
			Expect(
				resMsg.Payload.Variant,
			).To(Equal(apiframer.IteratorResponseVariantAck))
			Expect(resMsg.Payload.Ack).To(BeTrue())
			Expect(resMsg.Payload.Command).To(Equal(apiframer.IteratorCommandNext))
			Expect(resMsg.Payload.SeqNum).To(Equal(42))
		})

		It(
			"Should JSON-encode a data variant response with an empty frame",
			func(ctx SpecContext) {
				v := framer.NewCodec(ctx, codec.NewStatic(
					channel.Keys{1},
					[]telem.DataType{"int32"},
				))
				res := framer.IteratorResponse{
					Variant: apiframer.IteratorResponseVariantData,
					Frame:   framer.Frame{},
				}
				msg := http.WSMessage[framer.IteratorResponse]{
					Type:    "data",
					Payload: res,
				}
				encoded := MustSucceed(v.Encode(msg))
				Expect(encoded[0]).To(Equal(uint8(254)))
				var resMsg http.WSMessage[framer.IteratorResponse]
				Expect(v.Decode(encoded, &resMsg)).To(Succeed())
				Expect(
					resMsg.Payload.Variant,
				).To(Equal(apiframer.IteratorResponseVariantData))
				Expect(resMsg.Payload.Frame.Empty()).To(BeTrue())
			},
		)

		It("Should encode and decode an open message", func(ctx SpecContext) {
			v := framer.NewCodec(ctx, codec.NewStatic(
				channel.Keys{1},
				[]telem.DataType{"int32"},
			))
			msg := http.WSMessage[framer.IteratorResponse]{Type: http.WSMessageTypeOpen}
			encoded := MustSucceed(v.Encode(msg))
			var resMsg http.WSMessage[framer.IteratorResponse]
			Expect(v.Decode(encoded, &resMsg)).To(Succeed())
			Expect(resMsg.Type).To(Equal(http.WSMessageTypeOpen))
		})

		It("Should encode and decode a close message", func(ctx SpecContext) {
			v := framer.NewCodec(ctx, codec.NewStatic(
				channel.Keys{1},
				[]telem.DataType{"int32"},
			))
			msg := http.WSMessage[framer.IteratorResponse]{
				Type: http.WSMessageTypeClose,
			}
			encoded := MustSucceed(v.Encode(msg))
			var resMsg http.WSMessage[framer.IteratorResponse]
			Expect(v.Decode(encoded, &resMsg)).To(Succeed())
			Expect(resMsg.Type).To(Equal(http.WSMessageTypeClose))
		})

		It("Should drop non-frame metadata on the binary path", func(ctx SpecContext) {
			keys := channel.Keys{1}
			v := framer.NewCodec(
				ctx,
				codec.NewStatic(keys, []telem.DataType{"int32"}),
			)
			res := framer.IteratorResponse{
				Variant: apiframer.IteratorResponseVariantData,
				Command: apiframer.IteratorCommandNext,
				Ack:     true,
				SeqNum:  99,
				Frame: frame.NewMulti(
					keys,
					[]telem.Series{telem.NewSeriesV[int32](1, 2, 3)},
				),
			}
			msg := http.WSMessage[framer.IteratorResponse]{Type: "data", Payload: res}
			encoded := MustSucceed(v.Encode(msg))
			var resMsg http.WSMessage[framer.IteratorResponse]
			Expect(v.Decode(encoded, &resMsg)).To(Succeed())
			// On the binary data path only Variant and Frame survive.
			// Command, Ack, and SeqNum are intentionally not on the wire.
			Expect(
				resMsg.Payload.Variant,
			).To(Equal(apiframer.IteratorResponseVariantData))
			Expect(resMsg.Payload.Command).To(BeZero())
			Expect(resMsg.Payload.Ack).To(BeFalse())
			Expect(resMsg.Payload.SeqNum).To(Equal(0))
			Expect(
				SeriesAt(resMsg.Payload.Frame, 0),
			).To(MatchSeriesData(telem.NewSeriesV[int32](1, 2, 3)))
		})
	})

	Describe("Error paths and edge cases", func() {
		It(
			"Should return an error from EncodeStream when the value type is not recognized",
			func(ctx SpecContext) {
				v := framer.NewCodec(ctx, codec.NewStatic(
					channel.Keys{1},
					[]telem.DataType{"int32"},
				))
				Expect(
					v.Encode("not a websocket message"),
				).Error().
					To(MatchError(ContainSubstring("incompatible type")))
			},
		)

		It(
			"Should return an error from DecodeStream when the target type is not recognized",
			func(ctx SpecContext) {
				v := framer.NewCodec(ctx, codec.NewStatic(
					channel.Keys{1},
					[]telem.DataType{"int32"},
				))
				var target string
				Expect(
					v.Decode([]byte{0xFE}, &target),
				).To(MatchError(ContainSubstring("incompatible type")))
			},
		)

		It(
			"Should return an error from decodeWriteResponse when given a high-perf prefix",
			func(ctx SpecContext) {
				v := framer.NewCodec(ctx, codec.NewStatic(
					channel.Keys{1},
					[]telem.DataType{"int32"},
				))
				var resMsg http.WSMessage[framer.WriterResponse]
				Expect(
					v.Decode([]byte{0xFF}, &resMsg),
				).To(MatchError(ContainSubstring("unexpected high performance codec special character")))
			},
		)

		It(
			"Should keep the codec initialized across non-open iterator requests",
			func(ctx SpecContext) {
				keys := createVirtualChannels(ctx, 1)
				cdec := codec.NewDynamic(apiChannelSvc)
				v := framer.NewCodec(ctx, cdec)

				openReq := http.WSMessage[framer.IteratorRequest]{
					Type:    "data",
					Payload: framer.IteratorRequest{Keys: keys},
				}
				encOpen := MustSucceed(v.Encode(openReq))
				var decOpen http.WSMessage[framer.IteratorRequest]
				Expect(v.Decode(encOpen, &decOpen)).To(Succeed())
				Expect(cdec.Initialized()).To(BeTrue())

				nextReq := http.WSMessage[framer.IteratorRequest]{
					Type: "data",
					Payload: framer.IteratorRequest{
						Command: apiframer.IteratorCommandNext,
						Span:    telem.Second,
					},
				}
				encNext := MustSucceed(v.Encode(nextReq))
				var decNext http.WSMessage[framer.IteratorRequest]
				Expect(v.Decode(encNext, &decNext)).To(Succeed())
				Expect(cdec.Initialized()).To(BeTrue())
				Expect(decNext.Payload.Command).To(Equal(apiframer.IteratorCommandNext))
			},
		)

		It(
			"Should round-trip an iterator data response after a control message",
			func(ctx SpecContext) {
				keys := channel.Keys{1}
				v := framer.NewCodec(
					ctx,
					codec.NewStatic(keys, []telem.DataType{"int32"}),
				)
				openMsg := http.WSMessage[framer.IteratorResponse]{
					Type: http.WSMessageTypeOpen,
				}
				MustSucceed(v.Encode(openMsg))

				res := framer.IteratorResponse{
					Variant: apiframer.IteratorResponseVariantData,
					Frame: frame.NewMulti(
						keys,
						[]telem.Series{telem.NewSeriesV[int32](7, 8)},
					),
				}
				dataMsg := http.WSMessage[framer.IteratorResponse]{
					Type:    "data",
					Payload: res,
				}
				encoded := MustSucceed(v.Encode(dataMsg))
				Expect(encoded[0]).To(Equal(uint8(255)))
				var dec http.WSMessage[framer.IteratorResponse]
				Expect(v.Decode(encoded, &dec)).To(Succeed())
				Expect(
					SeriesAt(dec.Payload.Frame, 0),
				).To(MatchSeriesData(telem.NewSeriesV[int32](7, 8)))
			},
		)

		It(
			"Should round-trip a streamer response with an empty frame as JSON",
			func(ctx SpecContext) {
				v := framer.NewCodec(ctx, codec.NewStatic(
					channel.Keys{1},
					[]telem.DataType{"int32"},
				))
				res := framer.StreamerResponse{Frame: framer.Frame{}}
				msg := http.WSMessage[framer.StreamerResponse]{
					Type:    "data",
					Payload: res,
				}
				encoded := MustSucceed(v.Encode(msg))
				Expect(encoded[0]).To(Equal(uint8(254)))
				var dec http.WSMessage[framer.StreamerResponse]
				Expect(v.Decode(encoded, &dec)).To(Succeed())
				Expect(dec.Payload.Frame.Empty()).To(BeTrue())
			},
		)

		It(
			"Should round-trip a writer SetAuthority command via the JSON path",
			func(ctx SpecContext) {
				v := framer.NewCodec(ctx, codec.NewStatic(
					channel.Keys{1},
					[]telem.DataType{"int32"},
				))
				req := framer.WriterRequest{
					Command: apiframer.WriterCommandSetAuthority,
					Config: apiframer.WriterConfig{
						Keys:           channel.Keys{1},
						Authorities:    []uint32{255},
						ControlSubject: testWriter,
					},
				}
				msg := http.WSMessage[framer.WriterRequest]{Type: "data", Payload: req}
				encoded := MustSucceed(v.Encode(msg))
				Expect(encoded[0]).To(Equal(uint8(254)))
				var dec http.WSMessage[framer.WriterRequest]
				Expect(v.Decode(encoded, &dec)).To(Succeed())
				Expect(
					dec.Payload.Command,
				).To(Equal(apiframer.WriterCommandSetAuthority))
				Expect(dec.Payload.Config.Authorities).To(Equal([]uint32{255}))
			},
		)
	})
})

// createVirtualChannels creates count virtual int64 channels and returns their keys.
func createVirtualChannels(ctx context.Context, count int) channel.Keys {
	GinkgoHelper()
	channels := make([]channel.Channel, count)
	for i := range channels {
		channels[i] = channel.Channel{
			Handle:   UniqueChannelName(),
			DataType: telem.Int64T,
			Virtual:  true,
		}
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return channelSvc.NewWriter(tx).CreateMany(ctx, &channels)
	})).To(Succeed())
	return channel.KeysFromChannels(channels)
}
