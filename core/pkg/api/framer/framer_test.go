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
	"strconv"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/freighter"
	freightertestutil "github.com/synnaxlabs/freighter/testutil"
	"github.com/synnaxlabs/gorp"
	apiframer "github.com/synnaxlabs/synnax/pkg/api/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	svcframer "github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var errClientGone = errors.New("client gone")

type goneStream[RQ, RS freighter.Payload] struct{ request RQ }

func (s goneStream[RQ, RS]) Receive() (RQ, error) { return s.request, nil }

func (s goneStream[RQ, RS]) Send(RS) error { return errClientGone }

var _ = Describe("Framer", func() {
	Describe("Open acks", func() {
		var data channel.Channel
		BeforeEach(func(ctx SpecContext) {
			data = createStored(ctx, telem.Float32T)
		})

		It("Should release an iterator whose open ack fails", func(ctx SpecContext) {
			Expect(apiSvc.Iterate(rootCtx(ctx), goneStream[
				apiframer.IteratorRequest,
				apiframer.IteratorResponse,
			]{request: apiframer.IteratorRequest{
				Keys:   channel.Keys{data.Key()},
				Bounds: telem.TimeRangeMax,
			}})).To(MatchError(errClientGone))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Channel.NewWriter(tx).Delete(ctx, data.Key(), false)
			})).To(Succeed())
		})

		It("Should release a writer whose open ack fails", func(ctx SpecContext) {
			keys := channel.Keys{data.Key()}
			Expect(apiSvc.Write(rootCtx(ctx), goneStream[
				apiframer.WriterRequest,
				apiframer.WriterResponse,
			]{request: apiframer.WriterRequest{Config: apiframer.WriterConfig{
				ControlSubject: control.WriterSubject{Name: "gone"},
				Keys:           keys,
				Start:          telem.SecondTS,
				Authorities:    []uint32{uint32(control.AuthorityAbsolute)},
			}}})).To(MatchError(errClientGone))
			w := MustSucceed(framerSvc.OpenWriter(ctx, svcframer.WriterConfig{
				Start:             telem.SecondTS,
				Keys:              keys,
				Authorities:       []control.Authority{control.AuthorityAbsolute},
				ErrOnUnauthorized: new(true),
				ControlSubject:    testSubject,
			}))
			Expect(w.Close()).To(Succeed())
		})
	})

	createCalculated := func(ctx SpecContext, input channel.Channel) channel.Channel {
		GinkgoHelper()
		return MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Name:       UniqueChannelName(),
			DataType:   telem.Float32T,
			Expression: fmt.Sprintf("return %s * 2", input.Name),
		}))
	}
	// readerCtx returns a context whose subject may retrieve only the given channels.
	readerCtx := func(
		ctx SpecContext,
		readable ...channel.Channel,
	) freighter.Context {
		GinkgoHelper()
		keys := channel.KeysFromChannels(readable)
		u := createUserGranted(
			ctx,
			svcframer.ResourceIDs(keys)...,
		)
		return subjectCtx(ctx, u.ResourceID())
	}
	// calcReader returns a user that may retrieve only the data of calc.
	calcReader := func(ctx SpecContext, calc channel.Channel) user.User {
		GinkgoHelper()
		return createUserGranted(
			ctx,
			svcframer.ResourceIDs(channel.Keys{calc.Key()})...,
		)
	}
	// hidden matches a denial that names no record to subject.
	hidden := func(subject resource.ID) types.GomegaMatcher {
		return SatisfyAll(
			MatchError(access.ErrDenied),
			MatchError(fmt.Sprintf(
				"subject %s cannot retrieve a record that it cannot retrieve: %s",
				subject,
				access.ErrDenied,
			)),
		)
	}

	Describe("Iterate", func() {
		It(
			"Should deny a calculated channel whose input the subject cannot read",
			func(ctx SpecContext) {
				calc := createCalculated(ctx, createVirtual(ctx, telem.Float32T))
				u := calcReader(ctx, calc)
				client, server := freightertestutil.NewStreams[
					apiframer.IteratorRequest,
					apiframer.IteratorResponse,
				](ctx)
				DeferCleanup(client.CloseSend)
				done := make(chan error, 1)
				go func() {
					done <- apiSvc.Iterate(subjectCtx(ctx, u.ResourceID()), server)
				}()
				Expect(client.Send(apiframer.IteratorRequest{
					Keys:   channel.Keys{calc.Key()},
					Bounds: telem.TimeRangeMax,
				})).To(Succeed())
				Eventually(done).WithTimeout(5 * time.Second).
					Should(Receive(hidden(u.ResourceID())))
			},
		)

		It(
			"Should deny a calculation that only its record holds and whose input the "+
				"subject cannot read",
			func(ctx SpecContext) {
				input := createVirtual(ctx, telem.Float32T)
				output := createVirtual(ctx, telem.Float32T)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					c := calculation.Calculation{
						Output:     output.Key(),
						Expression: fmt.Sprintf("return %s * 2", input.Name),
					}
					return svc.Calculation.NewWriter(tx).Create(ctx, &c)
				})).To(Succeed())
				client, server := freightertestutil.NewStreams[
					apiframer.IteratorRequest,
					apiframer.IteratorResponse,
				](ctx)
				DeferCleanup(client.CloseSend)
				done := make(chan error, 1)
				go func() { done <- apiSvc.Iterate(readerCtx(ctx, output), server) }()
				Expect(client.Send(apiframer.IteratorRequest{
					Keys:   channel.Keys{output.Key()},
					Bounds: telem.TimeRangeMax,
				})).To(Succeed())
				Eventually(done).WithTimeout(5 * time.Second).
					Should(Receive(MatchError(access.ErrDenied)))
			},
		)

		It("Should acknowledge an iterator command", func(ctx SpecContext) {
			data := createStored(ctx, telem.Float32T)
			writeStored(ctx, data, telem.SecondTS, telem.NewSeriesV[float32](1, 2, 3))
			client, server := freightertestutil.NewStreams[
				apiframer.IteratorRequest,
				apiframer.IteratorResponse,
			](ctx)
			done := make(chan error, 1)
			go func() { done <- apiSvc.Iterate(rootCtx(ctx), server) }()
			Expect(client.Send(apiframer.IteratorRequest{
				Keys:   channel.Keys{data.Key()},
				Bounds: telem.TimeRangeMax,
			})).To(Succeed())
			Expect(client.Receive()).To(HaveField("Ack", BeTrue()))
			Expect(client.Send(apiframer.IteratorRequest{
				Command: apiframer.IteratorCommandSeekFirst,
			})).To(Succeed())
			Expect(client.Receive()).To(And(
				HaveField("Command", apiframer.IteratorCommandSeekFirst),
				HaveField("Ack", BeTrue()),
				HaveField("Error", Equal(errors.Payload{Type: errors.TypeNil})),
			))
			Expect(client.CloseSend()).To(Succeed())
			Eventually(done).WithTimeout(5 * time.Second).Should(Receive(BeNil()))
		})

		It("Should send an iterator error to the client with its channel named", func(
			ctx SpecContext,
		) {
			data := createStored(ctx, telem.Float32T)
			writeStored(ctx, data, telem.SecondTS, telem.NewSeriesV[float32](1, 2, 3))
			client, server := freightertestutil.NewStreams[
				apiframer.IteratorRequest,
				apiframer.IteratorResponse,
			](ctx)
			done := make(chan error, 1)
			go func() { done <- apiSvc.Iterate(rootCtx(ctx), server) }()
			Expect(client.Send(apiframer.IteratorRequest{
				Keys:   channel.Keys{data.Key()},
				Bounds: telem.TimeRangeMax,
			})).To(Succeed())
			Expect(client.Receive()).To(HaveField("Ack", BeTrue()))
			Expect(client.Send(apiframer.IteratorRequest{
				Command: apiframer.IteratorCommandSeekFirst,
			})).To(Succeed())
			Expect(client.Receive()).To(HaveField("Ack", BeTrue()))
			faultyFS.SetOptions(WithFailReadAt())
			DeferCleanup(func() { faultyFS.SetOptions() })
			Expect(client.Send(apiframer.IteratorRequest{
				Command: apiframer.IteratorCommandNext,
				Span:    apiframer.IteratorAutoSpan,
			})).To(Succeed())
			Expect(client.Receive()).To(HaveField("Ack", BeFalse()))
			Expect(client.Send(apiframer.IteratorRequest{
				Command: apiframer.IteratorCommandError,
			})).To(Succeed())
			Expect(client.Receive()).To(HaveField("Error", MatchError(SatisfyAll(
				ContainSubstring(fmt.Sprintf("channel %q", data.Name)),
				ContainSubstring(ErrFault.Error()),
			))))
			Expect(client.CloseSend()).To(Succeed())
			Eventually(done).WithTimeout(5 * time.Second).
				Should(Receive(MatchError(ContainSubstring(ErrFault.Error()))))
		})

		It("Should return the error of an iterator that fails", func(ctx SpecContext) {
			data := createStored(ctx, telem.Float32T)
			writeStored(
				ctx,
				data,
				telem.SecondTS,
				telem.NewSeriesV[float32](1, 2, 3, 4),
			)
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Float32T,
				Expression: fmt.Sprintf("return %s * 2", data.Name),
			}))
			client, server := freightertestutil.NewStreams[
				apiframer.IteratorRequest,
				apiframer.IteratorResponse,
			](ctx)
			DeferCleanup(client.CloseSend)
			done := make(chan error, 1)
			go func() { done <- apiSvc.Iterate(rootCtx(ctx), server) }()
			Expect(client.Send(apiframer.IteratorRequest{
				Keys:   channel.Keys{calc.Key()},
				Bounds: telem.TimeRangeMax,
				Reduction: telem.Reduction{Variant: telem.LimitReduction{
					Aggregation: telem.AggregationMinMax,
					PointLimit:  2,
				}},
			})).To(Succeed())
			Expect(client.Receive()).To(HaveField("Ack", BeTrue()))
			faultyFS.SetOptions(WithFailReadAt())
			DeferCleanup(func() { faultyFS.SetOptions() })
			// Setting bounds counts the samples in them, and the count fails.
			Expect(client.Send(apiframer.IteratorRequest{
				Command: apiframer.IteratorCommandSetBounds,
				Bounds:  telem.TimeRangeMax,
			})).To(Succeed())
			Eventually(done).WithTimeout(5 * time.Second).
				Should(Receive(MatchError(ContainSubstring(ErrFault.Error()))))
		})

		It("Should end with the error of a calculation when the client never asks for "+
			"it", func(ctx SpecContext) {
			data := createStored(ctx, telem.Int32T)
			writeStored(ctx, data, telem.SecondTS, telem.NewSeriesV[int32](1, 0, 2))
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				Expression: "return 10 / " + data.Name,
			}))
			client, server := freightertestutil.NewStreams[
				apiframer.IteratorRequest,
				apiframer.IteratorResponse,
			](ctx)
			done := make(chan error, 1)
			go func() { done <- apiSvc.Iterate(rootCtx(ctx), server) }()
			Expect(client.Send(apiframer.IteratorRequest{
				Keys:   channel.Keys{calc.Key()},
				Bounds: telem.TimeRangeMax,
			})).To(Succeed())
			Expect(client.Receive()).To(HaveField("Ack", BeTrue()))
			Expect(client.Send(apiframer.IteratorRequest{
				Command: apiframer.IteratorCommandSeekFirst,
			})).To(Succeed())
			Expect(client.Receive()).To(HaveField("Ack", BeTrue()))
			Expect(client.Send(apiframer.IteratorRequest{
				Command: apiframer.IteratorCommandNext,
				Span:    apiframer.IteratorAutoSpan,
			})).To(Succeed())
			Eventually(client.Receive).WithTimeout(5 * time.Second).Should(And(
				HaveField("Variant", apiframer.IteratorResponseVariantAck),
				HaveField("Ack", BeFalse()),
			))
			Expect(client.CloseSend()).To(Succeed())
			Eventually(done).WithTimeout(5 * time.Second).
				Should(Receive(MatchError(ContainSubstring("integer divide by zero"))))
		})
	})

	Describe("Read", func() {
		var data channel.Channel
		BeforeEach(func(ctx SpecContext) { data = createStored(ctx, telem.Float32T) })

		It("Should open iterators over the requested channels", func(
			ctx SpecContext,
		) {
			res := MustSucceed(apiSvc.Read(rootCtx(ctx), apiframer.ReadRequest{
				Keys:       channel.Keys{data.Key()},
				TimeRanges: []telem.TimeRange{telem.TimeRangeMax},
			}))
			iter := MustSucceed(
				res.OpenIterator(
					ctx,
					channel.Keys{data.Key()},
					res.TimeRanges[0],
					false,
				),
			)
			Expect(iter.Close()).To(Succeed())
			Expect(res.Channels).To(HaveLen(1))
			Expect(res.Channels[0].Key()).To(Equal(data.Key()))
		})

		It("Should reject a read with both latest and earliest", func(
			ctx SpecContext,
		) {
			Expect(apiSvc.Read(rootCtx(ctx), apiframer.ReadRequest{
				Keys:       channel.Keys{data.Key()},
				TimeRanges: []telem.TimeRange{telem.TimeRangeMax},
				Latest:     10,
				Earliest:   10,
			})).Error().To(MatchError(validate.ErrValidation))
		})

		It("Should reject a read with both earliest and a reduction", func(
			ctx SpecContext,
		) {
			Expect(apiSvc.Read(rootCtx(ctx), apiframer.ReadRequest{
				Keys:       channel.Keys{data.Key()},
				TimeRanges: []telem.TimeRange{telem.TimeRangeMax},
				Earliest:   10,
				Reduction: telem.Reduction{
					Variant: telem.LimitReduction{PointLimit: 10},
				},
			})).Error().To(MatchError(validate.ErrValidation))
		})

		It("Should reject a read with both latest and a reduction", func(
			ctx SpecContext,
		) {
			Expect(apiSvc.Read(rootCtx(ctx), apiframer.ReadRequest{
				Keys:       channel.Keys{data.Key()},
				TimeRanges: []telem.TimeRange{telem.TimeRangeMax},
				Latest:     10,
				Reduction: telem.Reduction{
					Variant: telem.LimitReduction{PointLimit: 10},
				},
			})).Error().To(MatchError(validate.ErrValidation))
		})

		DescribeTable(
			"Should sort the time ranges and merge those that overlap or touch",
			func(ctx SpecContext, ranges, expected []telem.TimeRange) {
				res := MustSucceed(apiSvc.Read(rootCtx(ctx), apiframer.ReadRequest{
					Keys:       channel.Keys{data.Key()},
					TimeRanges: ranges,
				}))
				Expect(res.TimeRanges).To(Equal(expected))
			},
			Entry(
				"one range",
				[]telem.TimeRange{telem.NewRangeSeconds(1, 2)},
				[]telem.TimeRange{telem.NewRangeSeconds(1, 2)},
			),
			Entry(
				"unsorted ranges",
				[]telem.TimeRange{
					telem.NewRangeSeconds(5, 6),
					telem.NewRangeSeconds(1, 2),
				},
				[]telem.TimeRange{
					telem.NewRangeSeconds(1, 2),
					telem.NewRangeSeconds(5, 6),
				},
			),
			Entry(
				"overlapping ranges",
				[]telem.TimeRange{
					telem.NewRangeSeconds(3, 6),
					telem.NewRangeSeconds(1, 4),
				},
				[]telem.TimeRange{telem.NewRangeSeconds(1, 6)},
			),
			Entry(
				"touching ranges",
				[]telem.TimeRange{
					telem.NewRangeSeconds(1, 2),
					telem.NewRangeSeconds(2, 3),
				},
				[]telem.TimeRange{telem.NewRangeSeconds(1, 3)},
			),
			Entry(
				"a range inside another",
				[]telem.TimeRange{
					telem.NewRangeSeconds(1, 9),
					telem.NewRangeSeconds(2, 3),
					telem.NewRangeSeconds(10, 11),
				},
				[]telem.TimeRange{
					telem.NewRangeSeconds(1, 9),
					telem.NewRangeSeconds(10, 11),
				},
			),
		)

		It("Should take latest over ranges that merge into one", func(
			ctx SpecContext,
		) {
			res := MustSucceed(apiSvc.Read(rootCtx(ctx), apiframer.ReadRequest{
				Keys: channel.Keys{data.Key()},
				TimeRanges: []telem.TimeRange{
					telem.NewRangeSeconds(1, 3),
					telem.NewRangeSeconds(2, 4),
				},
				Latest: 10,
			}))
			Expect(
				res.TimeRanges,
			).To(Equal([]telem.TimeRange{telem.NewRangeSeconds(1, 4)}))
		})

		DescribeTable(
			"Should reject a read with invalid time ranges",
			func(ctx SpecContext, req apiframer.ReadRequest, message string) {
				req.Keys = channel.Keys{data.Key()}
				Expect(apiSvc.Read(rootCtx(ctx), req)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(message)),
				))
			},
			Entry(
				"no ranges",
				apiframer.ReadRequest{},
				"a read must take at least one time range",
			),
			Entry(
				"a range that ends before it starts",
				apiframer.ReadRequest{TimeRanges: []telem.TimeRange{
					telem.NewRangeSeconds(1, 2),
					telem.NewRangeSeconds(5, 4),
				}},
				"which ends before it starts",
			),
			Entry(
				"latest over two ranges",
				apiframer.ReadRequest{
					TimeRanges: []telem.TimeRange{
						telem.NewRangeSeconds(1, 2),
						telem.NewRangeSeconds(3, 4),
					},
					Latest: 10,
				},
				"a read cannot take latest or earliest over more than one time range",
			),
			Entry(
				"earliest over two ranges",
				apiframer.ReadRequest{
					TimeRanges: []telem.TimeRange{
						telem.NewRangeSeconds(1, 2),
						telem.NewRangeSeconds(3, 4),
					},
					Earliest: 10,
				},
				"a read cannot take latest or earliest over more than one time range",
			),
			Entry(
				"a limit over two ranges",
				apiframer.ReadRequest{
					TimeRanges: []telem.TimeRange{
						telem.NewRangeSeconds(1, 2),
						telem.NewRangeSeconds(3, 4),
					},
					Reduction: telem.Reduction{
						Variant: telem.LimitReduction{PointLimit: 10},
					},
				},
				"a read cannot take a limit reduction over more than one time range",
			),
		)

		It("Should decode the data types of a JSON writer config", func() {
			var cfg apiframer.WriterConfig
			Expect(json.Codec.Decode([]byte(`{"data_types":{"7":"float32"}}`), &cfg)).
				To(Succeed())
			Expect(cfg.DataTypes).To(Equal(
				map[channel.Key]telem.DataType{7: telem.Float32T},
			))
		})

		DescribeTable(
			"Should decode the time ranges of a JSON body",
			func(body string, expected []telem.TimeRange) {
				var req apiframer.ReadRequest
				Expect(json.Codec.Decode([]byte(body), &req)).To(Succeed())
				Expect(req.TimeRanges).To(Equal(expected))
				Expect(req.Latest).To(BeEquivalentTo(3))
			},
			Entry(
				"time_ranges",
				`{"time_ranges":[{"start":5,"end":6},{"start":1,"end":2}],"latest":3}`,
				[]telem.TimeRange{{Start: 5, End: 6}, {Start: 1, End: 2}},
			),
			Entry(
				"bounds from a client that predates time_ranges",
				`{"bounds":{"start":1,"end":2},"latest":3}`,
				[]telem.TimeRange{{Start: 1, End: 2}},
			),
			Entry(
				"both",
				`{"time_ranges":[{"start":5,"end":6}],"bounds":{"start":1,"end":2},`+
					`"latest":3}`,
				[]telem.TimeRange{{Start: 5, End: 6}, {Start: 1, End: 2}},
			),
		)

		It("Should open iterators under the request's reduction", func(
			ctx SpecContext,
		) {
			writeStored(
				ctx,
				data,
				telem.SecondTS,
				telem.NewSeriesV[float32](1, 2, 3, 4, 5, 6, 7, 8),
			)
			reduction := telem.Reduction{Variant: telem.LimitReduction{
				Aggregation: telem.AggregationDecimate,
				PointLimit:  4,
			}}
			res := MustSucceed(apiSvc.Read(rootCtx(ctx), apiframer.ReadRequest{
				Keys:       channel.Keys{data.Key()},
				TimeRanges: []telem.TimeRange{telem.TimeRangeMax},
				Reduction:  reduction,
			}))
			Expect(res.Reduction).To(Equal(reduction))
			iter := MustSucceed(
				res.OpenIterator(
					ctx,
					channel.Keys{data.Key()},
					res.TimeRanges[0],
					false,
				),
			)
			Expect(iter.SeekFirst()).To(BeTrue())
			Expect(iter.Next(apiframer.IteratorAutoSpan)).To(BeTrue())
			series := iter.Value().Get(data.Key()).Series
			Expect(iter.Close()).To(Succeed())
			Expect(series).To(HaveLen(1))
			Expect(series[0].AlignmentMultiple).To(BeEquivalentTo(2))
			Expect(series[0]).To(MatchSeriesDataV[float32](1, 3, 5, 7))
		})

		It("Should pass on the request for contiguous alignments", func(
			ctx SpecContext,
		) {
			for _, body := range []string{`{}`, `{"contiguous":true}`} {
				var req apiframer.ReadRequest
				Expect(json.Codec.Decode([]byte(body), &req)).To(Succeed())
				req.Keys = channel.Keys{data.Key()}
				req.TimeRanges = []telem.TimeRange{telem.TimeRangeMax}
				res := MustSucceed(apiSvc.Read(rootCtx(ctx), req))
				Expect(res.Contiguous).To(Equal(req.Contiguous))
				Expect(res.Contiguous).To(Equal(body != `{}`))
			}
		})

		It("Should return an error when a key has no channel", func(ctx SpecContext) {
			Expect(apiSvc.Read(rootCtx(ctx), apiframer.ReadRequest{
				Keys:       channel.Keys{distchannel.NewKey(data.Key().Lease(), 9999)},
				TimeRanges: []telem.TimeRange{telem.TimeRangeMax},
			})).Error().To(MatchError(query.ErrNotFound))
		})

		Describe("Access control", func() {
			It("Should allow a subject that may read only the channel", func(
				ctx SpecContext,
			) {
				res := MustSucceed(apiSvc.Read(
					readerCtx(ctx, data),
					apiframer.ReadRequest{
						Keys:       channel.Keys{data.Key()},
						TimeRanges: []telem.TimeRange{telem.TimeRangeMax},
					},
				))
				Expect(channel.KeysFromChannels(res.Channels)).
					To(Equal(channel.Keys{data.Key()}))
			})

			It("Should deny a subject that may not read the channel", func(
				ctx SpecContext,
			) {
				u := createUserGranted(
					ctx,
					svcframer.ResourceIDs(
						channel.Keys{createVirtual(ctx, telem.Float32T).Key()},
					)...,
				)
				Expect(apiSvc.Read(
					subjectCtx(ctx, u.ResourceID()),
					apiframer.ReadRequest{
						Keys:       channel.Keys{data.Key()},
						TimeRanges: []telem.TimeRange{telem.TimeRangeMax},
					},
				)).Error().To(MatchError(access.ErrDenied))
			})

			It(
				"Should deny a calculated channel whose input the subject cannot read",
				func(ctx SpecContext) {
					calc := createCalculated(ctx, data)
					u := calcReader(ctx, calc)
					Expect(apiSvc.Read(
						subjectCtx(ctx, u.ResourceID()),
						apiframer.ReadRequest{
							Keys:       channel.Keys{calc.Key()},
							TimeRanges: []telem.TimeRange{telem.TimeRangeMax},
						},
					)).Error().To(hidden(u.ResourceID()))
				},
			)

			It(
				"Should name an input's data when the subject can retrieve its channel",
				func(ctx SpecContext) {
					calc := createCalculated(ctx, data)
					u := createUserGranted(
						ctx,
						svcframer.ResourceIDs(channel.Keys{calc.Key()})[0],
						channel.ResourceID(data.Key()),
					)
					Expect(apiSvc.Read(
						subjectCtx(ctx, u.ResourceID()),
						apiframer.ReadRequest{
							Keys:       channel.Keys{calc.Key()},
							TimeRanges: []telem.TimeRange{telem.TimeRangeMax},
						},
					)).Error().To(MatchError(access.Denied(
						rbactestutil.Subject(u.ResourceID()),
						access.ActionRetrieve,
						svcframer.ResourceIDs(channel.Keys{data.Key()})[0],
					)))
				},
			)
		})
	})

	Describe("Write", func() {
		newStreams := func(ctx SpecContext) (
			freighter.ClientStream[apiframer.WriterRequest, apiframer.WriterResponse],
			apiframer.WriterStream,
		) {
			return freightertestutil.NewStreams[
				apiframer.WriterRequest,
				apiframer.WriterResponse,
			](ctx)
		}

		It("Should refuse a writer on a change channel", func(ctx SpecContext) {
			var ch channel.Channel
			Expect(channelSvc.NewRetrieve().
				Where(channel.MatchNames("sy_range_set")).
				Entry(&ch).
				Exec(ctx, db)).To(Succeed())
			client, server := newStreams(ctx)
			Expect(client.Send(apiframer.WriterRequest{
				Config: apiframer.WriterConfig{
					Keys:           channel.Keys{ch.Key()},
					ControlSubject: testWriter,
				},
			})).To(Succeed())
			Expect(apiSvc.Write(rootCtx(ctx), server)).To(MatchError(fmt.Sprintf(
				"channel %d holds changes that only the Core writes: validation error",
				ch.Key(),
			)))
		})

		It(
			"Should refuse a writer on a key that has no channel",
			func(ctx SpecContext) {
				client, server := newStreams(ctx)
				Expect(client.Send(apiframer.WriterRequest{
					Config: apiframer.WriterConfig{
						Keys:           channel.Keys{distchannel.NewKey(1, 999999)},
						ControlSubject: testWriter,
					},
				})).To(Succeed())
				Expect(
					apiSvc.Write(rootCtx(ctx), server),
				).To(MatchError(query.ErrNotFound))
			},
		)

		It("Should refuse a first request that is not an open command", func(
			ctx SpecContext,
		) {
			client, server := newStreams(ctx)
			Expect(client.Send(apiframer.WriterRequest{
				Command: apiframer.WriterCommandWrite,
			})).To(Succeed())
			Expect(apiSvc.Write(rootCtx(ctx), server)).
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("must be an open command")),
				))
		})

		It("Should open a writer on a channel that holds no changes", func(
			ctx SpecContext,
		) {
			c := createVirtual(ctx, telem.Float32T)
			client, server := newStreams(ctx)
			done := make(chan error, 1)
			go func() { done <- apiSvc.Write(rootCtx(ctx), server) }()
			Expect(client.Send(apiframer.WriterRequest{
				Config: apiframer.WriterConfig{
					Keys:           channel.Keys{c.Key()},
					ControlSubject: testWriter,
				},
			})).To(Succeed())
			Expect(client.Receive()).
				To(HaveField("Command", svcframer.WriterCommandOpen))
			Expect(client.CloseSend()).To(Succeed())
			Eventually(done).WithTimeout(5 * time.Second).Should(Receive(BeNil()))
		})

		// holder opens a writer with no subject name under session, and returns the
		// subject that holds control of its channel.
		holder := func(ctx SpecContext, session auth.Session) control.Subject {
			GinkgoHelper()
			c := createVirtual(ctx, telem.Float32T)
			client, server := newStreams(ctx)
			done := make(chan error, 1)
			go func() { done <- apiSvc.Write(sessionCtx(ctx, session), server) }()
			Expect(client.Send(apiframer.WriterRequest{
				Config: apiframer.WriterConfig{Keys: channel.Keys{c.Key()}},
			})).To(Succeed())
			Expect(client.Receive()).
				To(HaveField("Command", svcframer.WriterCommandOpen))
			states := lo.Filter(
				dist.Framer.ControlStates(),
				func(s control.State[channel.Key], _ int) bool {
					return s.Resource == c.Key()
				},
			)
			Expect(states).To(HaveLen(1))
			Expect(client.CloseSend()).To(Succeed())
			Eventually(done).WithTimeout(5 * time.Second).Should(Receive(BeNil()))
			return states[0].Subject
		}
		// ownedBy matches a subject with name whose owner is id.
		ownedBy := func(name string, id resource.ID) types.GomegaMatcher {
			return SatisfyAll(
				HaveField("Name", name),
				HaveField("Owner", svcframer.SubjectReference(id)),
			)
		}

		It("Should name an unnamed subject after a user and its username", func(
			ctx SpecContext,
		) {
			session := auth.Session{Subject: root.ResourceID(), Credential: uuid.New()}
			Expect(holder(ctx, session)).
				To(ownedBy(root.Name+" ("+rootUsername+")", root.ResourceID()))
		})

		It("Should name an unnamed subject after a user with no password", func(
			ctx SpecContext,
		) {
			var u user.User
			Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				u, err = userSvc.NewWriter(tx).
					Create(ctx, user.User{Name: "No password", Role: root.Role})
				return err
			})).To(Succeed())
			session := auth.Session{Subject: u.ResourceID(), Credential: uuid.New()}
			Expect(holder(ctx, session)).To(ownedBy(u.Name, u.ResourceID()))
		})

		It("Should name an unnamed subject after a user and its API key", func(
			ctx SpecContext,
		) {
			var key apikey.APIKey
			Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				key, _, err = svc.APIKey.NewWriter(tx).
					Create(ctx, root.ResourceID(), "Test stand", apikey.Expiry{})
				return err
			})).To(Succeed())
			session := auth.Session{Subject: root.ResourceID(), Credential: key.Key}
			Expect(holder(ctx, session)).
				To(ownedBy(root.Name+" (Test stand)", root.ResourceID()))
		})

		It("Should name an unnamed subject after a rack and its API key", func(
			ctx SpecContext,
		) {
			r := rack.Rack{Name: "Bench rack"}
			var key apikey.APIKey
			Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				if err = svc.Rack.NewWriter(tx).Create(ctx, &r); err != nil {
					return err
				}
				key, _, err = svc.APIKey.NewWriter(tx).
					Create(ctx, r.ResourceID(), "Driver", apikey.Expiry{})
				return err
			})).To(Succeed())
			session := auth.Session{Subject: r.ResourceID(), Credential: key.Key}
			Expect(holder(ctx, session)).
				To(ownedBy("Bench rack (Driver)", r.ResourceID()))
		})

		// openedClock receives the reply to an open command, and returns the one clock
		// that it holds.
		openedClock := func(client freighter.ClientStream[
			apiframer.WriterRequest,
			apiframer.WriterResponse,
		],
		) channel.Key {
			GinkgoHelper()
			res := MustSucceed(client.Receive())
			Expect(res.Command).To(Equal(svcframer.WriterCommandOpen))
			Expect(res.Clocks).To(HaveLen(1))
			return res.Clocks[0]
		}

		// activities returns the first report of Watch.
		activities := func(ctx SpecContext) (first []installation.Activity) {
			GinkgoHelper()
			wCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			Expect(svc.Activity.Watch(wCtx, func(a []installation.Activity) {
				first = a
				cancel()
			})).To(Succeed())
			return first
		}

		DescribeTable(
			"Should list only an open writer that saves data",
			func(ctx SpecContext, virtual bool, mode svcframer.WriterMode, listed bool) {
				c := createChannel(ctx, telem.Float32T, virtual)
				name := c.Name + " writer"
				entry := HaveField("Variant", And(
					BeAssignableToTypeOf(installation.WriterActivity{}),
					HaveField("Name", name),
				))
				client, server := newStreams(ctx)
				done := make(chan error, 1)
				go func() { done <- apiSvc.Write(rootCtx(ctx), server) }()
				Expect(client.Send(apiframer.WriterRequest{
					Config: apiframer.WriterConfig{
						Keys:           channel.Keys{c.Key()},
						Start:          telem.SecondTS,
						ControlSubject: control.WriterSubject{Name: name},
						Mode:           mode,
					},
				})).To(Succeed())
				Expect(client.Receive()).
					To(HaveField("Command", svcframer.WriterCommandOpen))
				want := Not(ContainElement(entry))
				if listed {
					want = ContainElement(entry)
				}
				Expect(activities(ctx)).To(want)
				Expect(client.CloseSend()).To(Succeed())
				Eventually(done).WithTimeout(5 * time.Second).Should(Receive(BeNil()))
				Expect(activities(ctx)).ToNot(ContainElement(entry))
			},
			Entry("on a stored channel", false, svcframer.WriterMode(0), true),
			Entry("that only persists", false, svcframer.WriterModePersistOnly, true),
			Entry("that only streams", false, svcframer.WriterModeStreamOnly, false),
			Entry("on a virtual channel", true, svcframer.WriterMode(0), false),
		)

		It("Should acknowledge a commit", func(ctx SpecContext) {
			data := createStored(ctx, telem.Float32T)
			client, server := newStreams(ctx)
			done := make(chan error, 1)
			go func() { done <- apiSvc.Write(rootCtx(ctx), server) }()
			Expect(client.Send(apiframer.WriterRequest{
				Config: apiframer.WriterConfig{
					Keys:           channel.Keys{data.Key()},
					Start:          telem.SecondTS,
					ControlSubject: testWriter,
				},
			})).To(Succeed())
			clock := openedClock(client)
			Expect(client.Send(apiframer.WriterRequest{
				Command: apiframer.WriterCommandWrite,
				Frame: frame.NewMulti(
					channel.Keys{clock, data.Key()},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(1, 2, 3),
						telem.NewSeriesV[float32](1, 2, 3),
					},
				),
			})).To(Succeed())
			Expect(client.Send(apiframer.WriterRequest{
				Command: apiframer.WriterCommandCommit,
			})).To(Succeed())
			Expect(client.Receive()).To(And(
				HaveField("Command", apiframer.WriterCommandCommit),
				HaveField("Err", Equal(errors.Payload{Type: errors.TypeNil})),
				HaveField("End", 3*telem.SecondTS+1),
			))
			Expect(client.CloseSend()).To(Succeed())
			Eventually(done).WithTimeout(5 * time.Second).Should(Receive(BeNil()))
		})

		It("Should name the late samples of a write, and go on", func(ctx SpecContext) {
			data := createStored(ctx, telem.Float32T)
			client, server := newStreams(ctx)
			done := make(chan error, 1)
			go func() { done <- apiSvc.Write(rootCtx(ctx), server) }()
			Expect(client.Send(apiframer.WriterRequest{
				Config: apiframer.WriterConfig{
					Keys:           channel.Keys{data.Key()},
					Start:          telem.SecondTS,
					ControlSubject: testWriter,
					SkipsLate:      true,
				},
			})).To(Succeed())
			clock := openedClock(client)
			for _, stamps := range []telem.Series{
				telem.NewSeriesSecondsTSV(3), telem.NewSeriesSecondsTSV(2, 4),
			} {
				Expect(client.Send(apiframer.WriterRequest{
					Command: apiframer.WriterCommandWrite,
					Frame: frame.NewMulti(
						channel.Keys{clock, data.Key()},
						[]telem.Series{
							stamps,
							telem.NewSeries(make([]float32, stamps.Len())),
						},
					),
				})).To(Succeed())
			}
			Expect(client.Receive()).To(And(
				HaveField("Command", apiframer.WriterCommandWrite),
				HaveField("Err", Equal(errors.Payload{Type: errors.TypeNil})),
				HaveField("Late", Equal([]svcframer.WriterLate{{
					Clock:   clock,
					Keys:    channel.Keys{data.Key()},
					Samples: 1,
					Stamp:   2 * telem.SecondTS,
					Last:    3 * telem.SecondTS,
				}})),
			))
			Expect(client.Send(apiframer.WriterRequest{
				Command: apiframer.WriterCommandCommit,
			})).To(Succeed())
			Expect(client.Receive()).To(And(
				HaveField("Command", apiframer.WriterCommandCommit),
				HaveField("End", 4*telem.SecondTS+1),
				HaveField("Late", BeEmpty()),
			))
			Expect(client.CloseSend()).To(Succeed())
			Eventually(done).WithTimeout(5 * time.Second).Should(Receive(BeNil()))
		})

		// newValidating opens a service that encodes validation errors for the client.
		newValidating := func() *apiframer.Service {
			GinkgoHelper()
			return openService(svc, db, apiframer.ServiceConfig{
				Errors: errors.NewCodec(validate.ErrorProvider()),
			})
		}

		It("Should send the error of a write to the client as a validation error", func(
			ctx SpecContext,
		) {
			validating := newValidating()
			data := createStored(ctx, telem.Float32T)
			client, server := newStreams(ctx)
			done := make(chan error, 1)
			go func() { done <- validating.Write(rootCtx(ctx), server) }()
			Expect(client.Send(apiframer.WriterRequest{Config: apiframer.WriterConfig{
				ControlSubject: control.WriterSubject{Name: "lengths"},
				Keys:           channel.Keys{data.Key()},
				Start:          telem.SecondTS,
			}})).To(Succeed())
			clock := openedClock(client)
			Expect(client.Send(apiframer.WriterRequest{
				Command: svcframer.WriterCommandWrite,
				Frame: frame.NewMulti(channel.Keys{clock, data.Key()}, []telem.Series{
					telem.NewSeriesSecondsTSV(1, 2, 3),
					telem.NewSeriesV[float32](1, 2),
				}),
			})).To(Succeed())
			res := MustSucceed(client.Receive())
			Expect(res.Err.Type).To(Equal("sy.validation"))
			Expect(res.Err.Data).To(Equal(fmt.Sprintf(
				"channel %q: frame must have the same length for all series. The "+
					"rest of the series in the frame have length 3, while the series "+
					"for the channel has length 2. See "+
					"https://docs.synnaxlabs.com/reference/client/write-data#rule-1",
				data.Name,
			)))
			Expect(client.CloseSend()).To(Succeed())
			Eventually(done).WithTimeout(5 * time.Second).Should(Receive(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"frame must have the same length for all series",
				)),
			)))
		})

		It("Should end the domain of the clocks that a request names", func(
			ctx SpecContext,
		) {
			data := createStored(ctx, telem.Float32T)
			client, server := newStreams(ctx)
			done := make(chan error, 1)
			go func() { done <- apiSvc.Write(rootCtx(ctx), server) }()
			Expect(client.Send(apiframer.WriterRequest{Config: apiframer.WriterConfig{
				ControlSubject:   control.WriterSubject{Name: "domains"},
				Keys:             channel.Keys{data.Key()},
				Start:            telem.SecondTS,
				EnableAutoCommit: true,
			}})).To(Succeed())
			clock := openedClock(client)
			write := func(first telem.TimeStamp) {
				GinkgoHelper()
				Expect(client.Send(apiframer.WriterRequest{
					Command: svcframer.WriterCommandWrite,
					Frame: frame.NewMulti(
						channel.Keys{clock, data.Key()},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(first, first+1),
							telem.NewSeriesV[float32](1, 2),
						},
					),
				})).To(Succeed())
			}
			write(1)
			Expect(client.Send(apiframer.WriterRequest{
				Command: svcframer.WriterCommandEndDomain,
				Config:  apiframer.WriterConfig{Keys: channel.Keys{clock}},
			})).To(Succeed())
			Expect(client.Receive()).To(SatisfyAll(
				HaveField("Command", svcframer.WriterCommandEndDomain),
				HaveField("Authorized", BeTrue()),
			))
			write(10)
			Expect(client.CloseSend()).To(Succeed())
			Eventually(done).WithTimeout(5 * time.Second).Should(Receive(BeNil()))
			Expect(channelSvc.TimesWithData(ctx, data.Key(), telem.TimeRangeMax)).
				To(HaveExactElements(
					telem.TimeRange{Start: telem.SecondTS, End: 2*telem.SecondTS + 1},
					telem.TimeRange{
						Start: 10 * telem.SecondTS, End: 11*telem.SecondTS + 1,
					},
				))
		})

		It("Should send one line to the client for a write with no time", func(
			ctx SpecContext,
		) {
			validating := newValidating()
			data := createStored(ctx, telem.Float32T)
			client, server := newStreams(ctx)
			done := make(chan error, 1)
			go func() { done <- validating.Write(rootCtx(ctx), server) }()
			Expect(client.Send(apiframer.WriterRequest{Config: apiframer.WriterConfig{
				ControlSubject: control.WriterSubject{Name: "no time"},
				Keys:           channel.Keys{data.Key()},
				Start:          telem.SecondTS,
			}})).To(Succeed())
			Expect(
				client.Receive(),
			).To(HaveField("Command", svcframer.WriterCommandOpen))
			Expect(client.Send(apiframer.WriterRequest{
				Command: svcframer.WriterCommandWrite,
				Frame:   frame.NewUnary(data.Key(), telem.NewSeriesV[float32](1, 2)),
			})).To(Succeed())
			res := MustSucceed(client.Receive())
			Expect(res.Err.Type).To(Equal("sy.validation"))
			Expect(res.Err.Data).To(Equal(fmt.Sprintf(
				`channel %q: has no time in the write. Add "time", or open the writer `+
					`with arrival_timed.`,
				data.Name,
			)))
			Expect(client.CloseSend()).To(Succeed())
			Eventually(done).WithTimeout(5 * time.Second).
				Should(Receive(MatchError(validate.ErrValidation)))
		})

		It("Should reply with the key of a subject that names the login", func(
			ctx SpecContext,
		) {
			data := createStored(ctx, telem.Float32T)
			client, server := newStreams(ctx)
			done := make(chan error, 1)
			go func() { done <- apiSvc.Write(rootCtx(ctx), server) }()
			source := control.Reference{Type: "schematic", Key: uuid.New().String()}
			Expect(client.Send(apiframer.WriterRequest{Config: apiframer.WriterConfig{
				ControlSubject: control.WriterSubject{
					Name:   "Engine (ana)",
					Group:  3,
					Source: &source,
				},
				Keys:  channel.Keys{data.Key()},
				Start: telem.SecondTS,
			}})).To(Succeed())
			opened := MustSucceed(client.Receive())
			Expect(opened.Command).To(Equal(svcframer.WriterCommandOpen))
			MustSucceed(uuid.Parse(opened.SubjectKey))
			states := dist.Framer.ControlStates()
			Expect(states).To(ContainElement(SatisfyAll(
				HaveField("Resource", data.Key()),
				HaveField("Subject", control.Subject{
					Key:    opened.SubjectKey,
					Name:   "Engine (ana)",
					Source: &source,
					Owner:  svcframer.SubjectReference(root.ResourceID()),
				}),
			)))
			Expect(client.CloseSend()).To(Succeed())
			Eventually(done).WithTimeout(5 * time.Second).Should(Receive(BeNil()))
		})

		It(
			"Should name the control subject of a narrowed session after its scope",
			func(
				ctx SpecContext,
			) {
				data := createStored(ctx, telem.Float32T)
				client, server := newStreams(ctx)
				done := make(chan error, 1)
				go func() {
					done <- apiSvc.Write(sessionCtx(ctx, auth.Session{
						Subject:    root.ResourceID(),
						Credential: uuid.New(),
						Scope: &auth.Scope{
							Name: "Alice, through Core B",
							Permissions: []auth.Permission{{
								Types:   []resource.Type{resource.TypeFramer},
								Actions: access.AllActions,
							}},
						},
					}), server)
				}()
				Expect(
					client.Send(apiframer.WriterRequest{Config: apiframer.WriterConfig{
						ControlSubject: control.WriterSubject{Name: "Bob"},
						Keys:           channel.Keys{data.Key()},
						Start:          telem.SecondTS,
					}}),
				).To(Succeed())
				opened := MustSucceed(client.Receive())
				Expect(opened.Command).To(Equal(svcframer.WriterCommandOpen))
				Expect(dist.Framer.ControlStates()).To(ContainElement(SatisfyAll(
					HaveField("Resource", data.Key()),
					HaveField("Subject", control.Subject{
						Key:  opened.SubjectKey,
						Name: "Alice, through Core B",
					}),
				)))
				Expect(client.CloseSend()).To(Succeed())
				Eventually(done).WithTimeout(5 * time.Second).Should(Receive(BeNil()))
			},
			SpecTimeout(10*time.Second),
		)

		DescribeTable("Should refuse a source that names no resource",
			func(ctx SpecContext, source control.Reference, path, message string) {
				data := createStored(ctx, telem.Float32T)
				client, server := newStreams(ctx)
				Expect(client.Send(apiframer.WriterRequest{
					Config: apiframer.WriterConfig{
						ControlSubject: control.WriterSubject{Source: &source},
						Keys:           channel.Keys{data.Key()},
					},
				})).To(Succeed())
				Expect(apiSvc.Write(rootCtx(ctx), server)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("control_subject.source."+path)),
					MatchError(ContainSubstring(message)),
				))
			},
			Entry(
				"with an unknown type",
				control.Reference{Type: "clipboard", Key: "1"},
				"type",
				"invalid type: clipboard",
			),
			Entry(
				"with no key",
				control.Reference{Type: "schematic"},
				"key",
				"required",
			),
		)

		DescribeTable(
			"Should name a channel in a write error only when the subject can read it",
			func(
				ctx SpecContext,
				actions []access.Action,
				expected func(data channel.Channel) types.GomegaMatcher,
			) {
				data := createStored(ctx, telem.Float32T)
				keys := channel.Keys{data.Key()}
				u := createUserWith(ctx, actions, append(
					svcframer.ResourceIDs(keys),
					channel.ResourceIDsFromKeys(keys)...,
				)...)
				client, server := newStreams(ctx)
				done := make(chan error, 1)
				subject := subjectCtx(ctx, u.ResourceID())
				go func() { done <- apiSvc.Write(subject, server) }()
				Expect(client.Send(apiframer.WriterRequest{
					Config: apiframer.WriterConfig{
						ControlSubject: control.WriterSubject{Name: "hidden"},
						Keys:           keys,
						Start:          telem.SecondTS,
					},
				})).To(Succeed())
				clock := openedClock(client)
				Expect(client.Send(apiframer.WriterRequest{
					Command: svcframer.WriterCommandWrite,
					Frame: frame.NewMulti(
						channel.Keys{clock, data.Key()},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(1, 2, 3),
							telem.NewSeriesV[float32](1, 2),
						},
					),
				})).To(Succeed())
				res := MustSucceed(client.Receive())
				Expect(res.Err.Data).To(expected(data))
				Expect(client.CloseSend()).To(Succeed())
				Eventually(done).WithTimeout(5 * time.Second).Should(Receive(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						"frame must have the same length for all series",
					)),
				)))
			},
			Entry(
				"hidden from a subject that may only write",
				[]access.Action{access.ActionCreate},
				func(data channel.Channel) types.GomegaMatcher {
					return SatisfyAll(
						ContainSubstring("channel <%d>", data.Key()),
						Not(ContainSubstring(data.Name)),
					)
				},
			),
			Entry(
				"named to a subject that may also retrieve",
				[]access.Action{access.ActionCreate, access.ActionRetrieve},
				func(data channel.Channel) types.GomegaMatcher {
					return SatisfyAll(
						ContainSubstring("channel %q", data.Name),
						Not(ContainSubstring("channel <%d>", data.Key())),
					)
				},
			),
		)

		Describe("The clocks of a writer", func() {
			for fsName, openFS := range FileSystems {
				Context("FS:"+fsName, func() {
					var (
						st     storagetestutil.Layer
						nodeDB *gorp.DB
						l      *service.Layer
						api    *apiframer.Service
						data   channel.Channel
						keys   channel.Keys
						ack    apiframer.WriterResponse
					)
					BeforeEach(func(ctx SpecContext) {
						st = DeferClose(storagetestutil.OpenLayer(
							GinkgoT().Context(),
							storage.LayerConfig{
								TSFS:      openFS(),
								ClockKeys: countingClockKeys(),
							},
						))
						node := testutil.NewNode(
							ctx,
							distribution.LayerConfig{Storage: st.Layer},
						)
						nodeDB = node.DB
						l = MustOpenContext(layer.Open(ctx, node))
						StartRun(l.Framer.Run)
						api = openService(l, nodeDB, apiframer.ServiceConfig{
							Errors: errors.NewCodec(auth.ErrorProvider()),
						})
						data = channel.Channel{
							Name:     UniqueChannelName(),
							DataType: telem.Int64T,
						}
						Expect(nodeDB.WithTx(ctx, func(tx gorp.Tx) error {
							return l.Channel.NewWriter(tx).Create(ctx, &data)
						})).To(Succeed())
						keys = channel.Keys{data.Key()}
					})
					// open opens a writer of keys at 10s through the API, for a user
					// that may create the channels of creatable. It returns the client
					// stream and the error that the writer returns.
					open := func(
						ctx SpecContext,
						creatable ...channel.Channel,
					) (
						freighter.ClientStream[
							apiframer.WriterRequest,
							apiframer.WriterResponse,
						],
						chan error,
					) {
						GinkgoHelper()
						u := MustSucceed(rbactestutil.CreateUser(
							ctx, nodeDB, l.RBAC, l.User,
							user.User{Name: "api-framer-" + uuid.New().String()},
						))
						MustSucceed(rbactestutil.Grant(
							ctx, nodeDB, l.RBAC, l.User, u.Key,
							[]access.Action{access.ActionCreate},
							svcframer.ResourceIDs(
								channel.KeysFromChannels(creatable),
							)...,
						))
						client, server := newStreams(ctx)
						done := make(chan error, 1)
						go func() {
							done <- api.Write(subjectCtx(ctx, u.ResourceID()), server)
						}()
						Expect(client.Send(apiframer.WriterRequest{
							Config: apiframer.WriterConfig{
								ControlSubject: control.WriterSubject{Name: "clocks"},
								Keys:           keys,
								Start:          10 * telem.SecondTS,
							},
						})).To(Succeed())
						ack = MustSucceed(client.Receive())
						Expect(
							ack,
						).To(HaveField("Command", svcframer.WriterCommandOpen))
						return client, done
					}
					Describe("The clocks of the open reply", func() {
						// closeWriter ends the writer that open started.
						closeWriter := func(
							client freighter.ClientStream[
								apiframer.WriterRequest,
								apiframer.WriterResponse,
							],
							done chan error,
						) {
							GinkgoHelper()
							Expect(client.CloseSend()).To(Succeed())
							Eventually(
								done,
							).WithTimeout(5 * time.Second).
								Should(Receive(BeNil()))
						}
						It(
							"Should hold the clock of the stored channels once",
							func(ctx SpecContext) {
								other := channel.Channel{
									Name:     UniqueChannelName(),
									DataType: telem.Float64T,
								}
								Expect(nodeDB.WithTx(ctx, func(tx gorp.Tx) error {
									return l.Channel.NewWriter(tx).Create(ctx, &other)
								})).To(Succeed())
								keys = channel.Keys{data.Key(), other.Key()}
								client, done := open(ctx, data, other)
								Expect(ack.Clocks).To(Equal(
									channel.Keys{channel.Key(firstClock)},
								))
								closeWriter(client, done)
							},
						)
						It(
							"Should give a virtual channel no clock",
							func(ctx SpecContext) {
								virtual := channel.Channel{
									Name:     UniqueChannelName(),
									DataType: telem.Float64T,
									Virtual:  true,
								}
								Expect(nodeDB.WithTx(ctx, func(tx gorp.Tx) error {
									return l.Channel.NewWriter(tx).Create(ctx, &virtual)
								})).To(Succeed())
								keys = channel.Keys{virtual.Key()}
								client, done := open(ctx, virtual)
								Expect(ack.Clocks).To(BeEmpty())
								closeWriter(client, done)
							},
						)
						It(
							"Should give a calculated channel no clock",
							func(ctx SpecContext) {
								calc := MustSucceed(calctestutil.Creator{
									DB:          nodeDB,
									Channel:     l.Channel,
									Calculation: l.Calculation,
								}.Create(ctx, calctestutil.Calculation{
									Name: UniqueChannelName(),
									Expression: fmt.Sprintf(
										"return %s * 2",
										data.Name,
									),
								}))
								keys = channel.Keys{calc.Key()}
								client, done := open(ctx, calc)
								Expect(ack.Clocks).To(BeEmpty())
								closeWriter(client, done)
							},
						)
					})
					It(
						"Should store the samples of a subject that may create only the "+
							"channel under the clock",
						func(ctx SpecContext) {
							client, done := open(ctx, data)
							Expect(client.Send(apiframer.WriterRequest{
								Command: apiframer.WriterCommandWrite,
								Frame: frame.NewMulti(
									channel.Keys{ack.Clocks[0], data.Key()},
									[]telem.Series{
										telem.NewSeriesSecondsTSV(10, 11),
										telem.NewSeriesV[int64](1, 2),
									},
								),
							})).To(Succeed())
							Expect(client.Send(apiframer.WriterRequest{
								Command: apiframer.WriterCommandCommit,
							})).To(Succeed())
							Expect(client.Receive()).To(And(
								HaveField("Command", apiframer.WriterCommandCommit),
								HaveField(
									"Err",
									Equal(errors.Payload{Type: errors.TypeNil}),
								),
							))
							Expect(client.CloseSend()).To(Succeed())
							Eventually(done).WithTimeout(5 * time.Second).
								Should(Receive(BeNil()))
							stored := func(key channel.Key) []byte {
								GinkgoHelper()
								k := cesium.ChannelKey(key)
								return DataOf(MustSucceed(
									st.TS.Read(ctx, telem.TimeRangeMax, k),
								).Get(k))
							}
							Expect(stored(ack.Clocks[0])).
								To(Equal(telem.NewSeriesSecondsTSV(10, 11).Data))
							Expect(stored(data.Key())).
								To(Equal(telem.NewSeriesV[int64](1, 2).Data))
						},
						SpecTimeout(15*time.Second),
					)
				})
			}
		})

		It(
			"Should store the samples of a writer that stamps on arrival, for a subject "+
				"that may create only its channel",
			func(ctx SpecContext) {
				data := createStored(ctx, telem.Float32T)
				u := createUserWith(
					ctx,
					[]access.Action{access.ActionCreate},
					svcframer.ResourceIDs(channel.Keys{data.Key()})...,
				)
				client, server := newStreams(ctx)
				done := make(chan error, 1)
				go func() {
					done <- apiSvc.Write(subjectCtx(ctx, u.ResourceID()), server)
				}()
				Expect(client.Send(apiframer.WriterRequest{
					Config: apiframer.WriterConfig{
						ControlSubject: control.WriterSubject{Name: "arrival"},
						Keys:           channel.Keys{data.Key()},
						Start:          telem.SecondTS,
						ArrivalTimed:   true,
					},
				})).To(Succeed())
				Expect(
					client.Receive(),
				).To(HaveField("Command", svcframer.WriterCommandOpen))
				Expect(client.Send(apiframer.WriterRequest{
					Command: apiframer.WriterCommandWrite,
					Frame: frame.NewUnary(
						data.Key(),
						telem.NewSeriesV[float32](1, 2, 3),
					),
				})).To(Succeed())
				Expect(client.Send(apiframer.WriterRequest{
					Command: apiframer.WriterCommandCommit,
				})).To(Succeed())
				Expect(client.Receive()).To(And(
					HaveField("Command", apiframer.WriterCommandCommit),
					HaveField("Err", Equal(errors.Payload{Type: errors.TypeNil})),
				))
				Expect(client.CloseSend()).To(Succeed())
				Eventually(done).WithTimeout(5 * time.Second).Should(Receive(BeNil()))
				iter := MustSucceed(
					framerSvc.OpenIterator(ctx, svcframer.IteratorConfig{
						Keys:   channel.Keys{data.Key()},
						Bounds: telem.TimeRangeMax,
					}),
				)
				Expect(iter.SeekFirst()).To(BeTrue())
				Expect(iter.Next(telem.TimeSpanMax)).To(BeTrue())
				Expect(iter.Value().Get(data.Key()).Len()).To(Equal(int64(3)))
				Expect(iter.Close()).To(Succeed())
			},
			SpecTimeout(15*time.Second),
		)
	})

	Describe("Delete", func() {
		It("Should delete data by exact name and not read a name as a pattern", func(
			ctx SpecContext,
		) {
			first := createStored(ctx, telem.Float32T)
			second := createStored(ctx, telem.Float32T)
			for _, ch := range []channel.Channel{first, second} {
				writeStored(
					ctx,
					ch,
					telem.SecondTS,
					telem.NewSeriesV[float32](1, 2, 3),
				)
			}
			keys := channel.Keys{first.Key(), second.Key()}
			hasData := func() bool {
				GinkgoHelper()
				iter := MustSucceed(
					framerSvc.OpenIterator(ctx, svcframer.IteratorConfig{
						Keys:   keys,
						Bounds: telem.TimeRangeMax,
					}),
				)
				found := iter.SeekFirst()
				Expect(iter.Close()).To(Succeed())
				return found
			}
			// Each name is a path, so ".*" names a channel "*" in a folder.
			Expect(apiSvc.Delete(rootCtx(ctx), apiframer.DeleteRequest{
				Names:  []string{first.Name + ".*", second.Name + ".*"},
				Bounds: telem.TimeRangeMax,
			})).Error().To(MatchError(query.ErrNotFound))
			Expect(hasData()).To(BeTrue())
			Expect(apiSvc.Delete(rootCtx(ctx), apiframer.DeleteRequest{
				Names:  []string{first.Name, second.Name},
				Bounds: telem.TimeRangeMax,
			})).Error().ToNot(HaveOccurred())
			Expect(hasData()).To(BeFalse())
		})
	})

	Describe("Delete by a decomposed name", func() {
		It("Should delete the data of the channel that holds the name in NFC", func(
			ctx SpecContext,
		) {
			ch := createStored(ctx, telem.Float32T)
			// A Core with name validation off stored a name in NFC outside the rule.
			stored := ch
			stored.Name = ch.Name + "_\u00E9"
			Expect(
				gorp.WrapWriter[channel.Key, *channel.Channel](db).Set(ctx, &stored),
			).
				To(Succeed())
			name := ch.Name + "_e\u0301"
			keys := channel.Keys{ch.Key()}
			writeStored(ctx, ch, telem.SecondTS, telem.NewSeriesV[float32](1, 2, 3))
			Expect(apiSvc.Delete(rootCtx(ctx), apiframer.DeleteRequest{
				Names:  []string{name},
				Bounds: telem.TimeRangeMax,
			})).Error().ToNot(HaveOccurred())
			iter := MustSucceed(framerSvc.OpenIterator(ctx, svcframer.IteratorConfig{
				Keys:   keys,
				Bounds: telem.TimeRangeMax,
			}))
			Expect(iter.SeekFirst()).To(BeFalse())
			Expect(iter.Close()).To(Succeed())
		})
	})

	Describe("Stream", func() {
		var (
			readable = resource.ID{Type: resource.TypeTask, Key: "readable"}
			denied   = resource.ID{Type: resource.TypeTask, Key: "denied"}
			records  channel.Channel
			other    channel.Channel
			writer   *svcframer.Writer
			client   streamerClient
		)
		samples := func(ids ...resource.ID) telem.Series {
			series := telem.Series{DataType: telem.JSONT}
			for _, id := range ids {
				series.Data = append(
					series.Data,
					telem.MarshalVariableSample([]byte(strconv.Quote(id.String())))...,
				)
			}
			return series
		}
		received := func() []string {
			GinkgoHelper()
			res := MustSucceed(client.Receive())
			var out []string
			for _, series := range res.Frame.Get(records.Key()).Series {
				for sample := range series.Samples() {
					out = append(out, MustSucceed(strconv.Unquote(string(sample))))
				}
			}
			return out
		}
		// open runs in each spec, since a BeforeEach's context ends with the
		// BeforeEach.
		open := func(ctx SpecContext) {
			GinkgoHelper()
			records = createVirtual(ctx, telem.JSONT)
			other = createVirtual(ctx, telem.Float32T)
			keys := channel.Keys{records.Key(), other.Key()}
			svc := openService(svc, db, apiframer.ServiceConfig{
				Records: map[channel.Key]signals.Record{
					records.Key(): {Of: func(sample []byte) (resource.ID, error) {
						id, err := strconv.Unquote(string(sample))
						if err != nil {
							return resource.ID{}, err
						}
						return resource.ParseID(id)
					}},
				},
			})
			u := createUserGranted(
				ctx,
				append(svcframer.ResourceIDs(keys), readable)...,
			)
			var server apiframer.StreamerStream
			client, server = freightertestutil.NewStreams[
				apiframer.StreamerRequest,
				apiframer.StreamerResponse,
			](ctx)
			done := make(chan error, 1)
			go func() { done <- svc.Stream(subjectCtx(ctx, u.ResourceID()), server) }()
			DeferCleanup(func() {
				Expect(client.CloseSend()).To(Succeed())
				Eventually(done).WithTimeout(5 * time.Second).Should(Receive())
			})
			Expect(client.Send(apiframer.StreamerRequest{Keys: keys})).To(Succeed())
			Expect(MustSucceed(client.Receive()).Frame.Empty()).To(BeTrue())
			writer = MustSucceed(framerSvc.OpenWriter(ctx, svcframer.WriterConfig{
				Start:          telem.SecondTS,
				Keys:           keys,
				ControlSubject: testSubject,
			}))
			DeferCleanup(writer.Close)
		}

		It(
			"Should send only the samples that the subject can read",
			func(ctx SpecContext) {
				open(ctx)
				Expect(writer.Write(frame.NewUnary(
					records.Key(), samples(denied, readable, denied),
				))).To(BeTrue())
				Expect(received()).To(Equal([]string{readable.String()}))
			},
		)

		It("Should send no frame when the subject can read none of its samples", func(
			ctx SpecContext,
		) {
			open(ctx)
			Expect(writer.Write(frame.NewUnary(
				records.Key(), samples(denied),
			))).To(BeTrue())
			Expect(writer.Write(frame.NewUnary(
				records.Key(), samples(readable),
			))).To(BeTrue())
			Expect(received()).To(Equal([]string{readable.String()}))
		})

		It("Should keep the other channels of a frame", func(ctx SpecContext) {
			open(ctx)
			Expect(writer.Write(frame.NewMulti(
				channel.Keys{records.Key(), other.Key()},
				[]telem.Series{samples(denied), telem.NewSeriesV[float32](1)},
			))).To(BeTrue())
			res := MustSucceed(client.Receive())
			Expect(res.Frame.Get(records.Key()).Series).To(BeEmpty())
			Expect(res.Frame.Get(other.Key()).Series).To(HaveLen(1))
		})

		It(
			"Should leave a frame with no record channel as it is",
			func(ctx SpecContext) {
				open(ctx)
				Expect(writer.Write(frame.NewUnary(
					other.Key(), telem.NewSeriesV[float32](1, 2),
				))).To(BeTrue())
				res := MustSucceed(client.Receive())
				Expect(res.Frame.Get(other.Key()).Series).To(HaveLen(1))
			},
		)

		Describe("Access control", func() {
			// stream opens a stream on keys, and returns its client and a channel that
			// receives the error Stream returns.
			stream := func(
				ctx freighter.Context,
				keys channel.Keys,
			) (streamerClient, <-chan error) {
				GinkgoHelper()
				client, server := freightertestutil.NewStreams[
					apiframer.StreamerRequest,
					apiframer.StreamerResponse,
				](ctx)
				done := make(chan error, 1)
				stopped := make(chan struct{})
				go func() {
					defer close(stopped)
					done <- apiSvc.Stream(ctx, server)
				}()
				DeferCleanup(func() {
					Expect(client.CloseSend()).To(Succeed())
					Eventually(stopped).WithTimeout(5 * time.Second).Should(BeClosed())
				})
				Expect(client.Send(apiframer.StreamerRequest{Keys: keys})).To(Succeed())
				return client, done
			}

			It(
				"Should deny a calculated channel whose input the subject cannot read",
				func(ctx SpecContext) {
					calc := createCalculated(ctx, createVirtual(ctx, telem.Float32T))
					u := calcReader(ctx, calc)
					_, done := stream(
						subjectCtx(ctx, u.ResourceID()),
						channel.Keys{calc.Key()},
					)
					Eventually(done).WithTimeout(5 * time.Second).
						Should(Receive(hidden(u.ResourceID())))
				},
			)

			It(
				"Should end the stream on a later request for an unreadable channel",
				func(ctx SpecContext) {
					readable := createVirtual(ctx, telem.Float32T)
					secret := createVirtual(ctx, telem.Float32T)
					streamer, done := stream(
						readerCtx(ctx, readable),
						channel.Keys{readable.Key()},
					)
					Expect(
						MustSucceed(streamer.Receive()).Frame.Empty(),
					).To(BeTrue())
					Expect(streamer.Send(apiframer.StreamerRequest{
						Keys: channel.Keys{readable.Key(), secret.Key()},
					})).To(Succeed())
					Eventually(done).WithTimeout(5 * time.Second).
						Should(Receive(MatchError(access.ErrDenied)))
				},
			)

			It(
				"Should apply a later request that adds a channel the subject can read",
				func(ctx SpecContext) {
					first := createVirtual(ctx, telem.Float32T)
					second := createVirtual(ctx, telem.Float32T)
					streamer, _ := stream(
						readerCtx(ctx, first, second),
						channel.Keys{first.Key()},
					)
					Expect(
						MustSucceed(streamer.Receive()).Frame.Empty(),
					).To(BeTrue())
					Expect(streamer.Send(apiframer.StreamerRequest{
						Keys:         channel.Keys{first.Key(), second.Key()},
						AckRequested: true,
					})).To(Succeed())
					Expect(MustSucceed(streamer.Receive()).Ack).To(BeTrue())
					w := MustOpen(framerSvc.OpenWriter(ctx, svcframer.WriterConfig{
						Start:          telem.SecondTS,
						Keys:           channel.Keys{second.Key()},
						ControlSubject: testSubject,
					}))
					Expect(w.Write(frame.NewUnary(
						second.Key(), telem.NewSeriesV[float32](1),
					))).To(BeTrue())
					res := MustSucceed(streamer.Receive())
					Expect(res.Frame.Get(second.Key()).Series).To(HaveLen(1))
				},
			)
		})
	})

	Describe("Time", func() {
		var data channel.Channel
		BeforeEach(func(ctx SpecContext) { data = createStored(ctx, telem.Float32T) })
		// write writes two samples of data, the first at start, and returns their
		// clock.
		write := func(ctx SpecContext, start telem.TimeStamp) channel.Key {
			GinkgoHelper()
			return writeStored(ctx, data, start, telem.NewSeriesV[float32](1, 2))
		}
		// writeOther creates a second channel, and writes two samples of it and of data
		// at the same stamps. It returns the channel and the clock of the samples.
		writeOther := func(ctx SpecContext) (channel.Channel, channel.Key) {
			GinkgoHelper()
			other := createStored(ctx, telem.Float32T)
			w := MustSucceed(framerSvc.OpenWriter(ctx, svcframer.WriterConfig{
				Start:          telem.SecondTS,
				Keys:           channel.Keys{data.Key(), other.Key()},
				ControlSubject: testSubject,
			}))
			clock := w.Clocks()[data.Key()]
			Expect(w.Write(frame.NewMulti(
				channel.Keys{clock, data.Key(), other.Key()},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(1, 2),
					telem.NewSeriesV[float32](1, 2),
					telem.NewSeriesV[float32](3, 4),
				},
			))).To(BeTrue())
			Expect(w.Close()).To(Succeed())
			return other, clock
		}
		// read reads req through Read and returns the frame of its first span.
		read := func(ctx freighter.Context, req apiframer.ReadRequest) frame.Frame {
			GinkgoHelper()
			req.TimeRanges = []telem.TimeRange{telem.TimeRangeMax}
			res := MustSucceed(apiSvc.Read(ctx, req))
			iter := MustSucceed(
				res.OpenIterator(ctx, req.Keys, res.TimeRanges[0], false),
			)
			Expect(iter.SeekFirst()).To(BeTrue())
			Expect(iter.Next(apiframer.IteratorAutoSpan)).To(BeTrue())
			fr := iter.Value()
			Expect(iter.Close()).To(Succeed())
			return fr
		}
		// iterate reads ch through Iterate and returns the frame of its first span.
		iterate := func(ctx freighter.Context, ch channel.Channel) frame.Frame {
			GinkgoHelper()
			client, server := freightertestutil.NewStreams[
				apiframer.IteratorRequest,
				apiframer.IteratorResponse,
			](ctx)
			done := make(chan error, 1)
			go func() { done <- apiSvc.Iterate(ctx, server) }()
			Expect(client.Send(apiframer.IteratorRequest{
				Keys:   channel.Keys{ch.Key()},
				Bounds: telem.TimeRangeMax,
			})).To(Succeed())
			Expect(client.Receive()).To(HaveField("Ack", BeTrue()))
			Expect(client.Send(apiframer.IteratorRequest{
				Command: apiframer.IteratorCommandSeekFirst,
			})).To(Succeed())
			Expect(client.Receive()).To(HaveField("Ack", BeTrue()))
			Expect(client.Send(apiframer.IteratorRequest{
				Command: apiframer.IteratorCommandNext,
				Span:    apiframer.IteratorAutoSpan,
			})).To(Succeed())
			res := MustSucceed(client.Receive())
			Expect(res.Variant).To(Equal(apiframer.IteratorResponseVariantData))
			Expect(client.Receive()).To(HaveField("Ack", BeTrue()))
			Expect(client.CloseSend()).To(Succeed())
			Eventually(done).WithTimeout(5 * time.Second).Should(Receive(BeNil()))
			return res.Frame
		}
		// stream streams ch, writes data, and returns the first frame of the write and
		// the clock of its samples.
		stream := func(
			ctx freighter.Context,
			spec SpecContext,
			ch channel.Channel,
		) (frame.Frame, channel.Key) {
			GinkgoHelper()
			client := openStream(ctx, apiframer.StreamerRequest{
				Keys: channel.Keys{ch.Key()},
			})
			clock := write(spec, 10*telem.SecondTS)
			return MustSucceed(client.Receive()).Frame, clock
		}

		It("Should read the time of a channel for a subject that may read only the "+
			"channel", func(ctx SpecContext) {
			clock := write(ctx, telem.SecondTS)
			fr := read(readerCtx(ctx, data), apiframer.ReadRequest{
				Keys: channel.Keys{data.Key()},
			})
			Expect(fr.KeysSlice()).To(ConsistOf(clock, data.Key()))
		})

		It("Should read a channel untimed when the request marks it", func(
			ctx SpecContext,
		) {
			write(ctx, telem.SecondTS)
			fr := read(rootCtx(ctx), apiframer.ReadRequest{
				Keys:        channel.Keys{data.Key()},
				UntimedKeys: channel.Keys{data.Key()},
			})
			Expect(fr.KeysSlice()).To(Equal([]channel.Key{data.Key()}))
		})

		It("Should read a channel untimed when the request marks it twice", func(
			ctx SpecContext,
		) {
			write(ctx, telem.SecondTS)
			fr := read(rootCtx(ctx), apiframer.ReadRequest{
				Keys:        channel.Keys{data.Key()},
				UntimedKeys: channel.Keys{data.Key(), data.Key()},
			})
			Expect(fr.KeysSlice()).To(Equal([]channel.Key{data.Key()}))
		})

		It("Should read the time of a channel beside a channel the request marks "+
			"untimed", func(ctx SpecContext) {
			other, clock := writeOther(ctx)
			fr := read(rootCtx(ctx), apiframer.ReadRequest{
				Keys:        channel.Keys{data.Key(), other.Key()},
				UntimedKeys: channel.Keys{other.Key()},
			})
			Expect(fr.KeysSlice()).
				To(ConsistOf(clock, data.Key(), other.Key()))
		})

		It("Should give the types of the stored samples in the time ranges", func(
			ctx SpecContext,
		) {
			write(ctx, telem.SecondTS)
			w := MustSucceed(framerSvc.OpenWriter(ctx, svcframer.WriterConfig{
				Start:          10 * telem.SecondTS,
				Keys:           channel.Keys{data.Key()},
				ControlSubject: testSubject,
				DataTypes: map[channel.Key]telem.DataType{
					data.Key(): telem.StringT,
				},
			}))
			Expect(w.Write(frame.NewMulti(
				channel.Keys{w.Clocks()[data.Key()], data.Key()},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(10, 11),
					telem.NewSeriesV("a", "b"),
				},
			))).To(BeTrue())
			Expect(w.Close()).To(Succeed())
			types := func(ranges ...telem.TimeRange) []telem.DataType {
				GinkgoHelper()
				res := MustSucceed(apiSvc.Read(rootCtx(ctx), apiframer.ReadRequest{
					Keys: channel.Keys{data.Key()}, TimeRanges: ranges,
				}))
				return MustSucceed(res.StoredTypes(ctx, data.Key()))
			}
			first := telem.TimeRange{End: 5 * telem.SecondTS}
			second := telem.TimeRange{
				Start: 10 * telem.SecondTS,
				End:   telem.TimeStampMax,
			}
			Expect(types(first)).To(ConsistOf(telem.Float32T))
			Expect(types(second)).To(ConsistOf(telem.StringT))
			Expect(types(first, second)).To(ConsistOf(telem.Float32T, telem.StringT))
			Expect(types(telem.TimeRange{
				Start: 5 * telem.SecondTS, End: 6 * telem.SecondTS,
			})).To(BeEmpty())
		})

		It("Should give the samples in the unit that the request names", func(
			ctx SpecContext,
		) {
			pressure := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float64T,
				Units:    map[channel.UnitKey]string{channel.UnlabeledUnit: "MPa"},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, &pressure)
			})).To(Succeed())
			w := MustSucceed(framerSvc.OpenWriter(ctx, svcframer.WriterConfig{
				Start:          telem.SecondTS,
				Keys:           channel.Keys{pressure.Key()},
				ControlSubject: testSubject,
			}))
			Expect(w.Write(frame.NewMulti(
				channel.Keys{w.Clocks()[pressure.Key()], pressure.Key()},
				[]telem.Series{telem.NewSeriesSecondsTSV(1), telem.NewSeriesV(2.5)},
			))).To(BeTrue())
			Expect(w.Close()).To(Succeed())
			in := func(text string) apiframer.ReadRequest {
				return apiframer.ReadRequest{
					Keys:       channel.Keys{pressure.Key()},
					TimeRanges: []telem.TimeRange{telem.TimeRangeMax},
					Units: svcframer.UnitSelection{
						Texts: map[channel.Key]string{pressure.Key(): text},
					},
				}
			}
			fr := read(rootCtx(ctx), in("kPa"))
			Expect(fr.Get(pressure.Key()).Series[0].Unmarshal[float64]()).
				To(Equal([]float64{2500}))
			req := in("V")
			res := MustSucceed(apiSvc.Read(rootCtx(ctx), req))
			Expect(res.MixedUnits(ctx, pressure, res.TimeRanges)).
				To(HaveExactElements("V", "MPa"))
			Expect(res.Units).To(BeNil())
			req.UnitsRequested = true
			Expect(MustSucceed(apiSvc.Read(rootCtx(ctx), req)).Units.Texts).
				To(Equal(map[channel.Key]string{pressure.Key(): "V"}))
			Expect(apiSvc.Read(rootCtx(ctx), in(" "))).Error().
				To(MatchError(validate.ErrValidation))
		})

		It(
			"Should give an iterator the unit that it names, and send it with the open ack",
			func(ctx SpecContext) {
				reqCtx := rootCtx(ctx)
				client, server := freightertestutil.NewStreams[
					apiframer.IteratorRequest,
					apiframer.IteratorResponse,
				](reqCtx)
				done := make(chan error, 1)
				go func() { done <- apiSvc.Iterate(reqCtx, server) }()
				named := map[channel.Key]string{data.Key(): "psi"}
				Expect(client.Send(apiframer.IteratorRequest{
					Keys:   channel.Keys{data.Key()},
					Bounds: telem.TimeRangeMax,
					Units:  apiframer.UnitSelection{Texts: named},
				})).To(Succeed())
				Expect(MustSucceed(client.Receive()).Units.Texts).To(Equal(named))
				Expect(client.CloseSend()).To(Succeed())
				Eventually(done).WithTimeout(5 * time.Second).
					Should(Receive(BeNil()))
			},
		)

		It("Should add a unit that a client writer names to its channel", func(
			ctx SpecContext,
		) {
			reqCtx := rootCtx(ctx)
			client, server := freightertestutil.NewStreams[
				apiframer.WriterRequest,
				apiframer.WriterResponse,
			](reqCtx)
			done := make(chan error, 1)
			go func() { done <- apiSvc.Write(reqCtx, server) }()
			Expect(client.Send(apiframer.WriterRequest{
				Config: apiframer.WriterConfig{
					Start:          telem.SecondTS,
					Keys:           channel.Keys{data.Key()},
					ControlSubject: testWriter,
					Units:          map[channel.Key]string{data.Key(): "psi"},
				},
			})).To(Succeed())
			Expect(client.Receive()).
				To(HaveField("Command", svcframer.WriterCommandOpen))
			Expect(client.CloseSend()).To(Succeed())
			Eventually(done).WithTimeout(5 * time.Second).Should(Receive(BeNil()))
			var res channel.Channel
			Expect(channelSvc.NewRetrieve().
				Where(channel.MatchKeys(data.Key())).
				Entry(&res).
				Exec(ctx, db)).To(Succeed())
			Expect(res.Units).To(HaveLen(1))
			Expect(res.Units).To(ContainElement("psi"))
			Expect(res.Unit).To(Equal(channel.UnlabeledUnit))
		})

		Describe("Samples whose unit is lost", func() {
			// open opens a client writer that names the unit of the samples of ch as
			// lost, and returns the error of the writer once it ends.
			open := func(ctx SpecContext, ch channel.Channel) error {
				GinkgoHelper()
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &ch)
				})).To(Succeed())
				reqCtx := rootCtx(ctx)
				client, server := freightertestutil.NewStreams[
					apiframer.WriterRequest,
					apiframer.WriterResponse,
				](reqCtx)
				done := make(chan error, 1)
				go func() { done <- apiSvc.Write(reqCtx, server) }()
				Expect(client.Send(apiframer.WriterRequest{
					Config: apiframer.WriterConfig{
						Start:          telem.SecondTS,
						Keys:           channel.Keys{ch.Key()},
						ControlSubject: testWriter,
						UnitKeys: map[channel.Key]uint16{
							ch.Key(): telem.UnknownUnit,
						},
					},
				})).To(Succeed())
				Expect(client.CloseSend()).To(Succeed())
				var err error
				Eventually(done).WithTimeout(5 * time.Second).Should(Receive(&err))
				return err
			}

			It("Should take them for a copy", func(ctx SpecContext) {
				Expect(open(ctx, channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.Float64T,
					Origin:   &channel.Origin{Core: uuid.New(), Channel: 7},
				})).To(Succeed())
			})

			It("Should refuse them for a channel that is no copy", func(
				ctx SpecContext,
			) {
				Expect(open(ctx, channel.Channel{
					Name: UniqueChannelName(), DataType: telem.Float64T,
				})).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("unit_keys: ")),
					MatchError(ContainSubstring("is not a copy")),
				))
			})
		})

		It("Should iterate the time of a channel for a subject that may read only the "+
			"channel", func(ctx SpecContext) {
			clock := write(ctx, telem.SecondTS)
			Expect(iterate(readerCtx(ctx, data), data).KeysSlice()).
				To(ConsistOf(clock, data.Key()))
		})

		It("Should stream the time of a channel for a subject that may read only the "+
			"channel", func(ctx SpecContext) {
			fr, clock := stream(readerCtx(ctx, data), ctx, data)
			Expect(fr.KeysSlice()).To(ConsistOf(clock, data.Key()))
		})

		Describe("Calculations", func() {
			var calc channel.Channel
			BeforeEach(func(ctx SpecContext) { calc = createCalculated(ctx, data) })
			// get reads calc through one route and returns its first frame.
			type get func(spec SpecContext, ctx freighter.Context) frame.Frame
			var (
				readRoute get = func(
					spec SpecContext,
					ctx freighter.Context,
				) frame.Frame {
					GinkgoHelper()
					write(spec, telem.SecondTS)
					return read(ctx, apiframer.ReadRequest{
						Keys: channel.Keys{calc.Key()},
					})
				}
				iterateRoute get = func(
					spec SpecContext,
					ctx freighter.Context,
				) frame.Frame {
					GinkgoHelper()
					write(spec, telem.SecondTS)
					return iterate(ctx, calc)
				}
				streamRoute get = func(
					spec SpecContext,
					ctx freighter.Context,
				) frame.Frame {
					GinkgoHelper()
					fr, _ := stream(ctx, spec, calc)
					return fr
				}
			)

			// timed checks that fr holds samples of calc from start on with their time.
			timed := func(fr frame.Frame, start telem.TimeStamp) {
				GinkgoHelper()
				Expect(fr.Get(calc.Key()).Series).To(HaveLen(1))
				Expect(fr.Get(calc.Key()).Series[0]).To(
					MatchSeriesDataV[float32](2, 4),
				)
				stamps := fr.TimeOf(calc.Key())
				Expect(stamps.Series).To(HaveLen(1))
				Expect(stamps.Series[0]).To(
					MatchSeriesDataV(start, start+telem.SecondTS),
				)
			}

			DescribeTable(
				"Should send the time of a calculation to a subject that may read only "+
					"it and its input",
				func(ctx SpecContext, g get, start telem.TimeStamp) {
					timed(g(ctx, readerCtx(ctx, data, calc)), start)
				},
				Entry("in a read", readRoute, telem.SecondTS),
				Entry("in an iterator", iterateRoute, telem.SecondTS),
				Entry("in a streamer", streamRoute, 10*telem.SecondTS),
			)

			It("Should stream the time of a calculation with no primary", func(
				ctx SpecContext,
			) {
				c := MustSucceed(creator.CalculationOf(ctx, calc.Key()))
				Expect(gorp.NewUpdate[calculation.Key, *calculation.Calculation]().
					Where(gorp.MatchKeys[
						calculation.Key,
						*calculation.Calculation,
					](c.Key)).
					Change(func(
						_ gorp.Context,
						c *calculation.Calculation,
					) *calculation.Calculation {
						c.Primary = nil
						return c
					}).
					Exec(ctx, db)).To(Succeed())
				fr, _ := stream(readerCtx(ctx, data, calc), ctx, calc)
				timed(fr, 10*telem.SecondTS)
			})

			It("Should read the time of a calculation of two channels for a subject "+
				"that may read only it and them", func(ctx SpecContext) {
				other, _ := writeOther(ctx)
				sum := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.Float32T,
					Expression: fmt.Sprintf("return %s + %s", data.Name, other.Name),
				}))
				fr := read(readerCtx(ctx, data, other, sum), apiframer.ReadRequest{
					Keys: channel.Keys{sum.Key()},
				})
				Expect(fr.Get(sum.Key()).Series).To(HaveLen(1))
				Expect(fr.Get(sum.Key()).Series[0]).To(
					MatchSeriesDataV[float32](4, 6),
				)
				stamps := fr.TimeOf(sum.Key())
				Expect(stamps.Series).To(HaveLen(1))
				Expect(stamps.Series[0]).To(
					MatchSeriesDataV(telem.SecondTS, 2*telem.SecondTS),
				)
			})
		})

		It("Should stream the time of a channel that a key update adds", func(
			ctx SpecContext,
		) {
			other := createVirtual(ctx, telem.Float32T)
			sCtx := readerCtx(ctx, other, data)
			client := openStream(sCtx, apiframer.StreamerRequest{
				Keys: channel.Keys{other.Key()},
			})
			Expect(client.Send(apiframer.StreamerRequest{
				Keys:         channel.Keys{other.Key(), data.Key()},
				AckRequested: true,
			})).To(Succeed())
			Expect(MustSucceed(client.Receive()).Ack).To(BeTrue())
			clock := write(ctx, 10*telem.SecondTS)
			Expect(MustSucceed(client.Receive()).Frame.KeysSlice()).
				To(ConsistOf(clock, data.Key()))
		})
	})
})
