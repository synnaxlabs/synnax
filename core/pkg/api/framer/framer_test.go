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
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/freighter"
	freightertestutil "github.com/synnaxlabs/freighter/testutil"
	"github.com/synnaxlabs/gorp"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	apiframer "github.com/synnaxlabs/synnax/pkg/api/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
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
		var index channel.Channel
		BeforeEach(func(ctx SpecContext) {
			index = channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.TimestampT,
				IsIndex:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Channel.NewWriter(tx).Create(ctx, &index)
			})).To(Succeed())
		})

		It("Should release an iterator whose open ack fails", func(ctx SpecContext) {
			Expect(apiSvc.Iterate(rootCtx(ctx), goneStream[
				apiframer.IteratorRequest,
				apiframer.IteratorResponse,
			]{request: apiframer.IteratorRequest{
				Keys:   channel.Keys{index.Key()},
				Bounds: telem.TimeRangeMax,
			}})).To(MatchError(errClientGone))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Channel.NewWriter(tx).Delete(ctx, index.Key(), false)
			})).To(Succeed())
		})

		It("Should release a writer whose open ack fails", func(ctx SpecContext) {
			keys := channel.Keys{index.Key()}
			Expect(apiSvc.Write(rootCtx(ctx), goneStream[
				apiframer.WriterRequest,
				apiframer.WriterResponse,
			]{request: apiframer.WriterRequest{Config: apiframer.WriterConfig{
				ControlSubject: control.Subject{Key: "gone", Name: "gone"},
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

	createVirtual := func(ctx SpecContext) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float32T,
			Virtual:  true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Channel.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	createIndex := func(ctx SpecContext) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Channel.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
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
				"%s cannot retrieve a record that it cannot retrieve: %s",
				subject,
				access.ErrDenied,
			)),
		)
	}

	Describe("Iterate", func() {
		It(
			"Should deny a calculated channel whose input the subject cannot read",
			func(ctx SpecContext) {
				calc := createCalculated(ctx, createVirtual(ctx))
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
				input, output := createVirtual(ctx), createVirtual(ctx)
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
			index := createIndex(ctx)
			w := MustSucceed(framerSvc.OpenWriter(ctx, svcframer.WriterConfig{
				Start:          telem.SecondTS,
				Keys:           channel.Keys{index.Key()},
				ControlSubject: testSubject,
			}))
			Expect(w.Write(frame.NewUnary(
				index.Key(),
				telem.NewSeriesSecondsTSV(1, 2, 3),
			))).To(BeTrue())
			Expect(w.Close()).To(Succeed())
			client, server := freightertestutil.NewStreams[
				apiframer.IteratorRequest,
				apiframer.IteratorResponse,
			](ctx)
			done := make(chan error, 1)
			go func() { done <- apiSvc.Iterate(rootCtx(ctx), server) }()
			Expect(client.Send(apiframer.IteratorRequest{
				Keys:   channel.Keys{index.Key()},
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
			index := createIndex(ctx)
			w := MustSucceed(framerSvc.OpenWriter(ctx, svcframer.WriterConfig{
				ControlSubject: testSubject,
				Start:          telem.SecondTS,
				Keys:           channel.Keys{index.Key()},
			}))
			Expect(w.Write(frame.NewUnary(
				index.Key(),
				telem.NewSeriesSecondsTSV(1, 2, 3),
			))).To(BeTrue())
			Expect(w.Close()).To(Succeed())
			client, server := freightertestutil.NewStreams[
				apiframer.IteratorRequest,
				apiframer.IteratorResponse,
			](ctx)
			done := make(chan error, 1)
			go func() { done <- apiSvc.Iterate(rootCtx(ctx), server) }()
			Expect(client.Send(apiframer.IteratorRequest{
				Keys:   channel.Keys{index.Key()},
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
				ContainSubstring(fmt.Sprintf("channel %q", index.Name)),
				ContainSubstring(ErrFault.Error()),
			))))
			Expect(client.CloseSend()).To(Succeed())
			Eventually(done).WithTimeout(5 * time.Second).
				Should(Receive(MatchError(ContainSubstring(ErrFault.Error()))))
		})

		It("Should return the error of an iterator that fails", func(ctx SpecContext) {
			index := createIndex(ctx)
			data := channel.Channel{
				Name:       UniqueChannelName(),
				DataType:   telem.Float32T,
				LocalIndex: index.LocalKey,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Channel.NewWriter(tx).Create(ctx, &data)
			})).To(Succeed())
			keys := channel.Keys{index.Key(), data.Key()}
			w := MustSucceed(framerSvc.OpenWriter(ctx, svcframer.WriterConfig{
				Start:          telem.SecondTS,
				Keys:           keys,
				ControlSubject: testSubject,
			}))
			Expect(w.Write(frame.NewMulti(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(1, 2, 3, 4),
				telem.NewSeriesV[float32](1, 2, 3, 4),
			}))).To(BeTrue())
			Expect(w.Close()).To(Succeed())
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
			index := createIndex(ctx)
			data := channel.Channel{
				Name:       UniqueChannelName(),
				DataType:   telem.Int32T,
				LocalIndex: index.LocalKey,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Channel.NewWriter(tx).Create(ctx, &data)
			})).To(Succeed())
			keys := channel.Keys{index.Key(), data.Key()}
			w := MustSucceed(framerSvc.OpenWriter(ctx, svcframer.WriterConfig{
				Start:          telem.SecondTS,
				Keys:           keys,
				ControlSubject: testSubject,
			}))
			Expect(w.Write(frame.NewMulti(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(1, 2, 3),
				telem.NewSeriesV[int32](1, 0, 2),
			}))).To(BeTrue())
			Expect(w.Close()).To(Succeed())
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
		var (
			index channel.Channel
			data  channel.Channel
		)
		BeforeEach(func(ctx SpecContext) {
			index = channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.TimestampT,
				IsIndex:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Channel.NewWriter(tx).Create(ctx, &index)
			})).To(Succeed())
			data = channel.Channel{
				Name:       UniqueChannelName(),
				DataType:   telem.Float32T,
				LocalIndex: index.LocalKey,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Channel.NewWriter(tx).Create(ctx, &data)
			})).To(Succeed())
		})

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
					nil,
					false,
				),
			)
			Expect(iter.Close()).To(Succeed())
			Expect(res.Channels).To(HaveLen(1))
			Expect(res.Channels[0].Key()).To(Equal(data.Key()))
			Expect(res.Indexes).To(BeEmpty())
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

		It(
			"Should pull in the index channels an indexes-included request left out",
			func(ctx SpecContext) {
				res := MustSucceed(apiSvc.Read(rootCtx(ctx), apiframer.ReadRequest{
					Keys:               channel.Keys{data.Key()},
					TimeRanges:         []telem.TimeRange{telem.TimeRangeMax},
					TimestampsIncluded: true,
				}))
				Expect(res.Indexes).To(HaveLen(1))
				Expect(res.Indexes[0].Key()).To(Equal(index.Key()))
			},
		)

		It("Should not repeat an index the request already asked for", func(
			ctx SpecContext,
		) {
			res := MustSucceed(apiSvc.Read(rootCtx(ctx), apiframer.ReadRequest{
				Keys:               channel.Keys{data.Key(), index.Key()},
				TimeRanges:         []telem.TimeRange{telem.TimeRangeMax},
				TimestampsIncluded: true,
			}))
			Expect(res.Channels).To(HaveLen(2))
			Expect(res.Indexes).To(BeEmpty())
		})

		It("Should open iterators under the request's reduction", func(
			ctx SpecContext,
		) {
			keys := channel.Keys{index.Key(), data.Key()}
			w := MustSucceed(framerSvc.OpenWriter(ctx, svcframer.WriterConfig{
				Start:          telem.SecondTS,
				Keys:           keys,
				ControlSubject: testSubject,
			}))
			Expect(w.Write(frame.NewMulti(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5, 6, 7, 8),
				telem.NewSeriesV[float32](1, 2, 3, 4, 5, 6, 7, 8),
			}))).To(BeTrue())
			Expect(w.Close()).To(Succeed())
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
					nil,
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
				Keys:       channel.Keys{distchannel.NewKey(index.Leaseholder, 9999)},
				TimeRanges: []telem.TimeRange{telem.TimeRangeMax},
			})).Error().To(MatchError(query.ErrNotFound))
		})

		Describe("Access control", func() {
			It("Should deny a subject that cannot retrieve the pulled-in index", func(
				ctx SpecContext,
			) {
				u := createUserGranted(
					ctx,
					svcframer.ResourceIDs(channel.Keys{data.Key()})...,
				)
				Expect(apiSvc.Read(
					subjectCtx(ctx, u.ResourceID()),
					apiframer.ReadRequest{
						Keys:               channel.Keys{data.Key()},
						TimeRanges:         []telem.TimeRange{telem.TimeRangeMax},
						TimestampsIncluded: true,
					},
				)).Error().To(hidden(u.ResourceID()))
			})

			It(
				"Should name a pulled-in index's data when the subject can retrieve it",
				func(ctx SpecContext) {
					u := createUserGranted(
						ctx,
						svcframer.ResourceIDs(channel.Keys{data.Key()})[0],
						channel.ResourceID(index.Key()),
					)
					Expect(apiSvc.Read(
						subjectCtx(ctx, u.ResourceID()),
						apiframer.ReadRequest{
							Keys:               channel.Keys{data.Key()},
							TimeRanges:         []telem.TimeRange{telem.TimeRangeMax},
							TimestampsIncluded: true,
						},
					)).Error().To(MatchError(access.Denied(
						u.ResourceID(),
						access.ActionRetrieve,
						svcframer.ResourceIDs(channel.Keys{index.Key()})[0],
					)))
				},
			)

			It(
				"Should allow a subject granted only the channel when indexes are left out",
				func(ctx SpecContext) {
					u := createUserGranted(
						ctx,
						svcframer.ResourceIDs(channel.Keys{data.Key()})...,
					)
					res := MustSucceed(apiSvc.Read(
						subjectCtx(ctx, u.ResourceID()),
						apiframer.ReadRequest{
							Keys:       channel.Keys{data.Key()},
							TimeRanges: []telem.TimeRange{telem.TimeRangeMax},
						},
					))
					Expect(res.Indexes).To(BeEmpty())
				},
			)

			It("Should allow a subject granted both the channel and its index", func(
				ctx SpecContext,
			) {
				u := createUserGranted(
					ctx,
					svcframer.ResourceIDs(channel.Keys{data.Key(), index.Key()})...,
				)
				res := MustSucceed(apiSvc.Read(
					subjectCtx(ctx, u.ResourceID()),
					apiframer.ReadRequest{
						Keys:               channel.Keys{data.Key()},
						TimeRanges:         []telem.TimeRange{telem.TimeRangeMax},
						TimestampsIncluded: true,
					},
				))
				Expect(res.Indexes).To(HaveLen(1))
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
						u.ResourceID(),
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
					ControlSubject: testSubject,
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
						ControlSubject: testSubject,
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
			c := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Channel.NewWriter(tx).Create(ctx, &c)
			})).To(Succeed())
			client, server := newStreams(ctx)
			done := make(chan error, 1)
			go func() { done <- apiSvc.Write(rootCtx(ctx), server) }()
			Expect(client.Send(apiframer.WriterRequest{
				Config: apiframer.WriterConfig{
					Keys:           channel.Keys{c.Key()},
					ControlSubject: testSubject,
				},
			})).To(Succeed())
			Expect(client.Receive()).
				To(HaveField("Command", svcframer.WriterCommandOpen))
			Expect(client.CloseSend()).To(Succeed())
			Eventually(done).WithTimeout(5 * time.Second).Should(Receive(BeNil()))
		})

		// holderName opens a writer with no subject name under session, and returns the
		// name of the subject that holds control of its channel.
		holderName := func(ctx SpecContext, session auth.Session) string {
			GinkgoHelper()
			c := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Channel.NewWriter(tx).Create(ctx, &c)
			})).To(Succeed())
			client, server := newStreams(ctx)
			done := make(chan error, 1)
			go func() { done <- apiSvc.Write(sessionCtx(ctx, session), server) }()
			Expect(client.Send(apiframer.WriterRequest{
				Config: apiframer.WriterConfig{Keys: channel.Keys{c.Key()}},
			})).To(Succeed())
			Expect(client.Receive()).
				To(HaveField("Command", svcframer.WriterCommandOpen))
			states := MustSucceed(dist.Control.Retrieve(ctx, c.Key()))
			Expect(states).To(HaveLen(1))
			name := states[0].Subject.Name
			Expect(client.CloseSend()).To(Succeed())
			Eventually(done).WithTimeout(5 * time.Second).Should(Receive(BeNil()))
			return name
		}

		It("Should name an unnamed subject after a user and its username", func(
			ctx SpecContext,
		) {
			session := auth.Session{Subject: root.ResourceID(), Credential: uuid.New()}
			Expect(holderName(ctx, session)).
				To(Equal(root.Name + " (" + rootUsername + ")"))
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
			Expect(holderName(ctx, session)).To(Equal(u.Name))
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
			Expect(holderName(ctx, session)).To(Equal(root.Name + " (Test stand)"))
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
			Expect(holderName(ctx, session)).To(Equal("Bench rack (Driver)"))
		})

		It("Should acknowledge a commit", func(ctx SpecContext) {
			index := createIndex(ctx)
			client, server := newStreams(ctx)
			done := make(chan error, 1)
			go func() { done <- apiSvc.Write(rootCtx(ctx), server) }()
			Expect(client.Send(apiframer.WriterRequest{
				Config: apiframer.WriterConfig{
					Keys:           channel.Keys{index.Key()},
					Start:          telem.SecondTS,
					ControlSubject: testSubject,
				},
			})).To(Succeed())
			Expect(client.Receive()).
				To(HaveField("Command", svcframer.WriterCommandOpen))
			Expect(client.Send(apiframer.WriterRequest{
				Command: apiframer.WriterCommandWrite,
				Frame: frame.NewUnary(
					index.Key(),
					telem.NewSeriesSecondsTSV(1, 2, 3),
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
			index := createIndex(ctx)
			client, server := newStreams(ctx)
			done := make(chan error, 1)
			go func() { done <- apiSvc.Write(rootCtx(ctx), server) }()
			Expect(client.Send(apiframer.WriterRequest{
				Config: apiframer.WriterConfig{
					Keys:           channel.Keys{index.Key()},
					Start:          telem.SecondTS,
					ControlSubject: testSubject,
					SkipsLate:      true,
				},
			})).To(Succeed())
			Expect(client.Receive()).
				To(HaveField("Command", svcframer.WriterCommandOpen))
			for _, stamps := range []telem.Series{
				telem.NewSeriesSecondsTSV(3), telem.NewSeriesSecondsTSV(2, 4),
			} {
				Expect(client.Send(apiframer.WriterRequest{
					Command: apiframer.WriterCommandWrite,
					Frame:   frame.NewUnary(index.Key(), stamps),
				})).To(Succeed())
			}
			Expect(client.Receive()).To(And(
				HaveField("Command", apiframer.WriterCommandWrite),
				HaveField("Err", Equal(errors.Payload{Type: errors.TypeNil})),
				HaveField("Late", Equal([]svcframer.WriterLate{{
					Clock:   index.Key(),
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
			return MustSucceed(apiframer.NewService(apiframer.ServiceConfig{
				Namer:       namer,
				DB:          db,
				Framer:      framerSvc,
				Channel:     channelSvc,
				Calculation: svc.Calculation,
				RBAC:        rbacSvc,
				Errors:      errors.NewCodec(validate.ErrorProvider()),
				User:        userSvc,
				APIKey:      svc.APIKey,
				Password:    svc.Password,
				Rack:        svc.Rack,
				Task:        svc.Task,
			}))
		}

		It("Should send the error of a write to the client as a validation error", func(
			ctx SpecContext,
		) {
			validating := newValidating()
			index := createIndex(ctx)
			data := channel.Channel{
				Name:       UniqueChannelName(),
				DataType:   telem.Float32T,
				LocalIndex: index.LocalKey,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Channel.NewWriter(tx).Create(ctx, &data)
			})).To(Succeed())
			keys := channel.Keys{index.Key(), data.Key()}
			client, server := newStreams(ctx)
			done := make(chan error, 1)
			go func() { done <- validating.Write(rootCtx(ctx), server) }()
			Expect(client.Send(apiframer.WriterRequest{Config: apiframer.WriterConfig{
				ControlSubject: control.Subject{Key: "lengths"},
				Keys:           keys,
				Start:          telem.SecondTS,
			}})).To(Succeed())
			Expect(
				client.Receive(),
			).To(HaveField("Command", svcframer.WriterCommandOpen))
			Expect(client.Send(apiframer.WriterRequest{
				Command: svcframer.WriterCommandWrite,
				Frame: frame.NewMulti(keys, []telem.Series{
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

		It("Should send one line to the client for a write with no index data", func(
			ctx SpecContext,
		) {
			validating := newValidating()
			index := createIndex(ctx)
			data := channel.Channel{
				Name:       UniqueChannelName(),
				DataType:   telem.Float32T,
				LocalIndex: index.LocalKey,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Channel.NewWriter(tx).Create(ctx, &data)
			})).To(Succeed())
			client, server := newStreams(ctx)
			done := make(chan error, 1)
			go func() { done <- validating.Write(rootCtx(ctx), server) }()
			Expect(client.Send(apiframer.WriterRequest{Config: apiframer.WriterConfig{
				ControlSubject: control.Subject{Key: "no index"},
				Keys:           channel.Keys{index.Key(), data.Key()},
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
				"channel %q: received no data for index channel, which must be "+
					"provided when writing to its data channels: channel %q: needs "+
					"the index",
				index.Name,
				data.Name,
			)))
			Expect(client.CloseSend()).To(Succeed())
			Eventually(done).WithTimeout(5 * time.Second).
				Should(Receive(MatchError(validate.ErrValidation)))
		})

		DescribeTable(
			"Should name a channel in a write error only when the subject can read it",
			func(
				ctx SpecContext,
				actions []access.Action,
				expected func(index, data channel.Channel) types.GomegaMatcher,
			) {
				index := createIndex(ctx)
				data := channel.Channel{
					Name:       UniqueChannelName(),
					DataType:   telem.Float32T,
					LocalIndex: index.LocalKey,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.Channel.NewWriter(tx).Create(ctx, &data)
				})).To(Succeed())
				keys := channel.Keys{index.Key(), data.Key()}
				u := MustSucceed(rbactestutil.CreateUser(
					ctx, db, rbacSvc, userSvc,
					user.User{Name: "api-framer-" + uuid.New().String()},
				))
				MustSucceed(rbactestutil.Grant(
					ctx, db, rbacSvc, userSvc, u.Key,
					actions,
					append(
						svcframer.ResourceIDs(keys),
						channel.ResourceIDsFromKeys(keys)...,
					)...,
				))
				client, server := newStreams(ctx)
				done := make(chan error, 1)
				subject := subjectCtx(ctx, u.ResourceID())
				go func() { done <- apiSvc.Write(subject, server) }()
				Expect(client.Send(apiframer.WriterRequest{
					Config: apiframer.WriterConfig{
						ControlSubject: control.Subject{Key: "hidden"},
						Keys:           keys,
						Start:          telem.SecondTS,
					},
				})).To(Succeed())
				Expect(
					client.Receive(),
				).To(HaveField("Command", svcframer.WriterCommandOpen))
				Expect(client.Send(apiframer.WriterRequest{
					Command: svcframer.WriterCommandWrite,
					Frame: frame.NewMulti(keys, []telem.Series{
						telem.NewSeriesSecondsTSV(1, 2, 3),
						telem.NewSeriesV[float32](1, 2),
					}),
				})).To(Succeed())
				res := MustSucceed(client.Receive())
				Expect(res.Err.Data).To(expected(index, data))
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
				func(index, data channel.Channel) types.GomegaMatcher {
					return SatisfyAll(
						ContainSubstring("channel <%d>", data.Key()),
						Not(ContainSubstring(data.Name)),
						Not(ContainSubstring(index.Name)),
					)
				},
			),
			Entry(
				"named to a subject that may also retrieve",
				[]access.Action{access.ActionCreate, access.ActionRetrieve},
				func(_, data channel.Channel) types.GomegaMatcher {
					return SatisfyAll(
						ContainSubstring("channel %q", data.Name),
						Not(ContainSubstring("channel <%d>", data.Key())),
					)
				},
			),
		)

		Describe("The index of a written channel on the pointer log", func() {
			// pickedClock is the first clock key that storage picks, which names no
			// channel.
			const pickedClock = uint32(1<<20 | 1<<19)
			for fsName, openFS := range FileSystems {
				Context("FS:"+fsName, func() {
					var (
						st      storagetestutil.Layer
						nodeDB  *gorp.DB
						l       *service.Layer
						api     *apiframer.Service
						idx     channel.Channel
						indexed channel.Channel
						keys    channel.Keys
						ack     apiframer.WriterResponse
					)
					BeforeEach(func(ctx SpecContext) {
						st = DeferClose(storagetestutil.OpenLayer(
							GinkgoT().Context(),
							storage.LayerConfig{
								TSFS: openFS(),
								ClockKeys: func(
									_ context.Context,
									n int,
								) ([]cesium.ChannelKey, error) {
									keys := make([]cesium.ChannelKey, n)
									for i := range keys {
										keys[i] = pickedClock + uint32(i)
									}
									return keys, nil
								},
							},
						))
						node := testutil.NewNode(
							ctx,
							distribution.LayerConfig{Storage: st.Layer},
						)
						nodeDB = node.DB
						l = MustOpenContext(layer.Open(ctx, node))
						StartRun(l.Framer.Run)
						api = MustSucceed(apiframer.NewService(apiframer.ServiceConfig{
							Namer: MustSucceed(apichannel.NewNamer(
								apichannel.NamerConfig{
									DB:      nodeDB,
									Channel: l.Channel,
									RBAC:    l.RBAC,
								},
							)),
							DB:          nodeDB,
							Framer:      l.Framer,
							Channel:     l.Channel,
							Calculation: l.Calculation,
							RBAC:        l.RBAC,
							Errors:      errors.NewCodec(auth.ErrorProvider()),
							User:        l.User,
							APIKey:      l.APIKey,
							Password:    l.Password,
							Rack:        l.Rack,
							Task:        l.Task,
						}))
						idx = channel.Channel{
							Name:     UniqueChannelName(),
							DataType: telem.TimestampT,
							IsIndex:  true,
						}
						Expect(nodeDB.WithTx(ctx, func(tx gorp.Tx) error {
							return l.Channel.NewWriter(tx).Create(ctx, &idx)
						})).To(Succeed())
						indexed = channel.Channel{
							Name:       UniqueChannelName(),
							DataType:   telem.Int64T,
							LocalIndex: idx.LocalKey,
						}
						Expect(nodeDB.WithTx(ctx, func(tx gorp.Tx) error {
							return l.Channel.NewWriter(tx).Create(ctx, &indexed)
						})).To(Succeed())
						keys = channel.Keys{indexed.Key()}
					})
					// open opens a writer of indexed at 10s through the API, for a user
					// that may create the channels of creatable. It returns the client
					// stream and the error that the writer returns.
					open := func(
						ctx SpecContext,
						authority control.Authority,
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
								ControlSubject: control.Subject{Name: "indexed"},
								Keys:           keys,
								Start:          10 * telem.SecondTS,
								Authorities:    []uint32{uint32(authority)},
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
							"Should hold the index that the user may write",
							func(ctx SpecContext) {
								client, done := open(ctx, 100, indexed, idx)
								Expect(ack.Clocks).To(Equal(channel.Keys{idx.Key()}))
								closeWriter(client, done)
							},
						)
						It(
							"Should hold the clock that storage picked for a channel "+
								"with no index",
							func(ctx SpecContext) {
								free := channel.Channel{
									Name:     UniqueChannelName(),
									DataType: telem.Float64T,
								}
								Expect(nodeDB.WithTx(ctx, func(tx gorp.Tx) error {
									return l.Channel.NewWriter(tx).Create(ctx, &free)
								})).To(Succeed())
								keys = channel.Keys{indexed.Key(), free.Key()}
								client, done := open(ctx, 100, indexed, idx, free)
								Expect(ack.Clocks).To(Equal(
									channel.Keys{idx.Key(), channel.Key(pickedClock)},
								))
								closeWriter(client, done)
							},
						)
						It(
							"Should leave out an index that the user may not write",
							func(ctx SpecContext) {
								client, done := open(ctx, 100, indexed)
								Expect(ack.Clocks).To(BeEmpty())
								closeWriter(client, done)
							},
						)
						It(
							"Should hold an index of the open list once",
							func(ctx SpecContext) {
								keys = channel.Keys{indexed.Key(), idx.Key()}
								client, done := open(ctx, 100, indexed, idx)
								Expect(ack.Clocks).To(Equal(channel.Keys{idx.Key()}))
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
								client, done := open(ctx, 100, virtual)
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
										indexed.Name,
									),
								}))
								Expect(calc.Index()).To(BeZero())
								keys = channel.Keys{calc.Key()}
								client, done := open(ctx, 100, calc)
								Expect(ack.Clocks).To(BeEmpty())
								closeWriter(client, done)
							},
						)
					})
					// openHolder opens a writer of idx at 10s that writes stamps and
					// commits them.
					openHolder := func(
						ctx SpecContext,
						seconds ...telem.TimeStamp,
					) *svcframer.Writer {
						GinkgoHelper()
						w := DeferClose(MustSucceed(l.Framer.OpenWriter(
							ctx,
							svcframer.WriterConfig{
								ControlSubject:   control.Subject{Name: "holder"},
								Keys:             channel.Keys{idx.Key()},
								Start:            10 * telem.SecondTS,
								Authorities:      []control.Authority{100},
								EnableAutoCommit: new(false),
								Sync:             new(true),
							},
						)))
						Expect(w.Write(frame.NewUnary(
							idx.Key(),
							telem.NewSeriesSecondsTSV(seconds...),
						))).To(BeTrue())
						MustCommit(w)
						return w
					}
					// stamped returns a frame of idx and indexed.
					stamped := func(second telem.TimeStamp, value int64) frame.Frame {
						return frame.NewMulti(
							channel.Keys{idx.Key(), indexed.Key()},
							[]telem.Series{
								telem.NewSeriesSecondsTSV(second),
								telem.NewSeriesV(value),
							},
						)
					}
					commit := func(client freighter.ClientStream[
						apiframer.WriterRequest,
						apiframer.WriterResponse,
					],
					) {
						GinkgoHelper()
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
					}
					stored := func(ctx SpecContext, ch channel.Channel) []byte {
						GinkgoHelper()
						key := cesium.ChannelKey(ch.Key())
						return DataOf(MustSucceed(
							st.TS.Read(ctx, telem.TimeRangeMax, key),
						).Get(key))
					}

					Context("For a subject that may create only the channel", func() {
						It("Should stop the writer at a series of the index", func(
							ctx SpecContext,
						) {
							client, done := open(ctx, 200, indexed)
							Expect(client.Send(apiframer.WriterRequest{
								Command: apiframer.WriterCommandWrite,
								Frame:   stamped(10, 1),
							})).To(Succeed())
							Expect(client.CloseSend()).To(Succeed())
							Eventually(done).WithTimeout(5 * time.Second).
								Should(Receive(SatisfyAll(
									MatchError(access.ErrDenied),
									MatchError(fmt.Sprintf(
										"channel <%d>: writer may not write the "+
											"index: %s",
										idx.Key(),
										access.ErrDenied,
									)),
								)))
							Expect(stored(ctx, idx)).To(BeEmpty())
						}, SpecTimeout(15*time.Second))

						It("Should leave the index to the writer that holds it", func(
							ctx SpecContext,
						) {
							holder := openHolder(ctx, 10, 11)
							client, done := open(ctx, 200, indexed)
							Expect(client.Send(apiframer.WriterRequest{
								Command: apiframer.WriterCommandWrite,
								Frame:   stamped(12, 1),
							})).To(Succeed())
							Expect(client.CloseSend()).To(Succeed())
							Eventually(done).WithTimeout(5 * time.Second).
								Should(Receive(MatchError(access.ErrDenied)))
							Expect(holder.Write(frame.NewUnary(
								idx.Key(),
								telem.NewSeriesSecondsTSV(12, 13),
							))).To(BeTrue())
							MustCommit(holder)
							Expect(stored(ctx, idx)).To(Equal(
								telem.NewSeriesSecondsTSV(10, 11, 12, 13).Data,
							))
							Expect(stored(ctx, indexed)).To(BeEmpty())
						}, SpecTimeout(15*time.Second))

						It("Should write the channel against the stored stamps of the "+
							"index", func(ctx SpecContext) {
							openHolder(ctx, 10, 11, 12)
							client, done := open(ctx, 200, indexed)
							Expect(client.Send(apiframer.WriterRequest{
								Command: apiframer.WriterCommandWrite,
								Frame: frame.NewUnary(
									indexed.Key(),
									telem.NewSeriesV[int64](1, 2, 3),
								),
							})).To(Succeed())
							commit(client)
							Expect(client.CloseSend()).To(Succeed())
							Eventually(done).WithTimeout(5 * time.Second).
								Should(Receive(BeNil()))
							Expect(stored(ctx, indexed)).To(Equal(
								telem.NewSeriesV[int64](1, 2, 3).Data,
							))
						}, SpecTimeout(15*time.Second))
					})

					It("Should take the index from its holder for a subject that may "+
						"create both channels", func(ctx SpecContext) {
						holder := openHolder(ctx, 10, 11, 12)
						client, done := open(ctx, 200, indexed, idx)
						Expect(client.Send(apiframer.WriterRequest{
							Command: apiframer.WriterCommandWrite,
							Frame: frame.NewUnary(
								indexed.Key(),
								telem.NewSeriesV[int64](1, 2, 3),
							),
						})).To(Succeed())
						commit(client)
						Expect(client.Send(apiframer.WriterRequest{
							Command: apiframer.WriterCommandWrite,
							Frame:   stamped(20, 4),
						})).To(Succeed())
						commit(client)
						Expect(holder.Write(frame.NewUnary(
							idx.Key(),
							telem.NewSeriesSecondsTSV(21),
						))).To(BeFalse())
						Expect(client.CloseSend()).To(Succeed())
						Eventually(done).WithTimeout(5 * time.Second).
							Should(Receive(BeNil()))
						Expect(stored(ctx, idx)).To(Equal(
							telem.NewSeriesSecondsTSV(10, 11, 12, 20).Data,
						))
						Expect(stored(ctx, indexed)).To(Equal(
							telem.NewSeriesV[int64](1, 2, 3, 4).Data,
						))
					}, SpecTimeout(15*time.Second))
				})
			}
		})

		Describe("The indexes of a writer that auto indexes", func() {
			// createIndexed creates an index and a data channel of it.
			createIndexed := func(ctx SpecContext) (channel.Channel, channel.Channel) {
				GinkgoHelper()
				index := createIndex(ctx)
				data := channel.Channel{
					Name:       UniqueChannelName(),
					DataType:   telem.Float32T,
					LocalIndex: index.LocalKey,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.Channel.NewWriter(tx).Create(ctx, &data)
				})).To(Succeed())
				return index, data
			}
			// open sends the config of a writer of data at 1s to the API, for a new
			// user that may create the channels of creatable. It returns the user, the
			// client stream, and the error that the writer returns.
			open := func(
				ctx SpecContext,
				data channel.Channel,
				autoIndex bool,
				creatable ...channel.Channel,
			) (
				user.User,
				freighter.ClientStream[
					apiframer.WriterRequest,
					apiframer.WriterResponse,
				],
				chan error,
			) {
				GinkgoHelper()
				u := MustSucceed(rbactestutil.CreateUser(
					ctx, db, rbacSvc, userSvc,
					user.User{Name: "api-framer-" + uuid.New().String()},
				))
				MustSucceed(rbactestutil.Grant(
					ctx, db, rbacSvc, userSvc, u.Key,
					[]access.Action{access.ActionCreate},
					svcframer.ResourceIDs(channel.KeysFromChannels(creatable))...,
				))
				client, server := newStreams(ctx)
				done := make(chan error, 1)
				go func() {
					done <- apiSvc.Write(subjectCtx(ctx, u.ResourceID()), server)
				}()
				Expect(client.Send(apiframer.WriterRequest{
					Config: apiframer.WriterConfig{
						ControlSubject: control.Subject{Name: "auto index"},
						Keys:           channel.Keys{data.Key()},
						Start:          telem.SecondTS,
						AutoIndex:      autoIndex,
					},
				})).To(Succeed())
				return u, client, done
			}
			// writeAndCommit sends a write of data and a commit.
			writeAndCommit := func(
				client freighter.ClientStream[
					apiframer.WriterRequest,
					apiframer.WriterResponse,
				],
				data channel.Channel,
			) {
				GinkgoHelper()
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
			}
			// stamps returns the number of stored samples of index.
			stamps := func(ctx SpecContext, index channel.Channel) int64 {
				GinkgoHelper()
				iter := MustSucceed(
					framerSvc.OpenIterator(ctx, svcframer.IteratorConfig{
						Keys:   channel.Keys{index.Key()},
						Bounds: telem.TimeRangeMax,
					}),
				)
				var n int64
				if iter.SeekFirst() {
					for iter.Next(telem.TimeSpanMax) {
						n += iter.Value().Get(index.Key()).Len()
					}
				}
				Expect(iter.Close()).To(Succeed())
				return n
			}

			It("Should refuse to open for a subject that may create only the channel",
				func(ctx SpecContext) {
					index, data := createIndexed(ctx)
					u, client, done := open(ctx, data, true, data)
					writeAndCommit(client, data)
					Expect(client.CloseSend()).To(Succeed())
					Eventually(done).WithTimeout(5 * time.Second).Should(Receive(
						MatchError(access.Denied(
							u.ResourceID(),
							access.ActionCreate,
							svcframer.ResourceIDs(channel.Keys{index.Key()})[0],
						)),
					))
					Expect(stamps(ctx, index)).To(BeZero())
				},
			)

			It("Should stamp the index for a subject that may create both channels",
				func(ctx SpecContext) {
					index, data := createIndexed(ctx)
					_, client, done := open(ctx, data, true, data, index)
					Expect(
						client.Receive(),
					).To(HaveField("Command", svcframer.WriterCommandOpen))
					writeAndCommit(client, data)
					Expect(client.Receive()).To(And(
						HaveField("Command", apiframer.WriterCommandCommit),
						HaveField("Err", Equal(errors.Payload{Type: errors.TypeNil})),
					))
					Expect(client.CloseSend()).To(Succeed())
					Eventually(done).WithTimeout(5 * time.Second).
						Should(Receive(BeNil()))
					Expect(stamps(ctx, index)).To(Equal(int64(3)))
				},
				SpecTimeout(15*time.Second),
			)

			It("Should stamp an index once for two channels of it",
				func(ctx SpecContext) {
					index, data := createIndexed(ctx)
					other := channel.Channel{
						Name:       UniqueChannelName(),
						DataType:   telem.Float32T,
						LocalIndex: index.LocalKey,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.Channel.NewWriter(tx).Create(ctx, &other)
					})).To(Succeed())
					u := MustSucceed(rbactestutil.CreateUser(
						ctx, db, rbacSvc, userSvc,
						user.User{Name: "api-framer-" + uuid.New().String()},
					))
					MustSucceed(rbactestutil.Grant(
						ctx, db, rbacSvc, userSvc, u.Key,
						[]access.Action{access.ActionCreate},
						svcframer.ResourceIDs(
							channel.Keys{index.Key(), data.Key(), other.Key()},
						)...,
					))
					client, server := newStreams(ctx)
					done := make(chan error, 1)
					go func() {
						done <- apiSvc.Write(subjectCtx(ctx, u.ResourceID()), server)
					}()
					Expect(client.Send(apiframer.WriterRequest{
						Config: apiframer.WriterConfig{
							ControlSubject: control.Subject{Name: "auto index"},
							Keys:           channel.Keys{data.Key(), other.Key()},
							Start:          telem.SecondTS,
							AutoIndex:      true,
						},
					})).To(Succeed())
					Expect(
						client.Receive(),
					).To(HaveField("Command", svcframer.WriterCommandOpen))
					Expect(client.Send(apiframer.WriterRequest{
						Command: apiframer.WriterCommandWrite,
						Frame: frame.NewMulti(
							channel.Keys{data.Key(), other.Key()},
							[]telem.Series{
								telem.NewSeriesV[float32](1, 2, 3),
								telem.NewSeriesV[float32](4, 5, 6),
							},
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
					Eventually(done).WithTimeout(5 * time.Second).
						Should(Receive(BeNil()))
					Expect(stamps(ctx, index)).To(Equal(int64(3)))
				},
				SpecTimeout(15*time.Second),
			)

			DescribeTable("Should open for a subject that may create only the channel",
				func(
					ctx SpecContext,
					autoIndex bool,
					create func(SpecContext) channel.Channel,
				) {
					ch := create(ctx)
					_, client, done := open(ctx, ch, autoIndex, ch)
					Expect(
						client.Receive(),
					).To(HaveField("Command", svcframer.WriterCommandOpen))
					Expect(client.CloseSend()).To(Succeed())
					Eventually(done).WithTimeout(5 * time.Second).
						Should(Receive(BeNil()))
				},
				Entry(
					"a writer that does not auto index",
					false,
					func(ctx SpecContext) channel.Channel {
						_, data := createIndexed(ctx)
						return data
					},
					SpecTimeout(15*time.Second),
				),
				Entry(
					"a writer that auto indexes a calculated channel, whose index it "+
						"does not stamp",
					true,
					func(ctx SpecContext) channel.Channel {
						return createCalculated(ctx, createVirtual(ctx))
					},
					SpecTimeout(15*time.Second),
				),
			)
		})
	})

	Describe("Delete", func() {
		It("Should delete data by exact name and not read a name as a pattern", func(
			ctx SpecContext,
		) {
			index := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.TimestampT,
				IsIndex:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Channel.NewWriter(tx).Create(ctx, &index)
			})).To(Succeed())
			data := channel.Channel{
				Name:       UniqueChannelName(),
				DataType:   telem.Float32T,
				LocalIndex: index.LocalKey,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Channel.NewWriter(tx).Create(ctx, &data)
			})).To(Succeed())
			keys := channel.Keys{index.Key(), data.Key()}
			w := MustSucceed(framerSvc.OpenWriter(ctx, svcframer.WriterConfig{
				Start:          telem.SecondTS,
				Keys:           keys,
				ControlSubject: testSubject,
			}))
			Expect(w.Write(frame.NewMulti(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(1, 2, 3),
				telem.NewSeriesV[float32](1, 2, 3),
			}))).To(BeTrue())
			Expect(w.Close()).To(Succeed())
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
			Expect(apiSvc.Delete(rootCtx(ctx), db, apiframer.DeleteRequest{
				Names:  []string{index.Name + ".*", data.Name + ".*"},
				Bounds: telem.TimeRangeMax,
			})).Error().To(MatchError(query.ErrNotFound))
			Expect(hasData()).To(BeTrue())
			Expect(apiSvc.Delete(rootCtx(ctx), db, apiframer.DeleteRequest{
				Names:  []string{index.Name, data.Name},
				Bounds: telem.TimeRangeMax,
			})).Error().ToNot(HaveOccurred())
			Expect(hasData()).To(BeFalse())
		})
	})

	Describe("Delete by a decomposed name", func() {
		It("Should delete the data of the channel that holds the name in NFC", func(
			ctx SpecContext,
		) {
			index := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.TimestampT,
				IsIndex:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Channel.NewWriter(tx).Create(ctx, &index)
			})).To(Succeed())
			// A Core with name validation off stored a name in NFC outside the rule.
			stored := index
			stored.Name = index.Name + "_\u00E9"
			Expect(
				gorp.WrapWriter[channel.Key, *channel.Channel](db).Set(ctx, &stored),
			).
				To(Succeed())
			name := index.Name + "_e\u0301"
			keys := channel.Keys{index.Key()}
			w := MustSucceed(framerSvc.OpenWriter(ctx, svcframer.WriterConfig{
				Start:          telem.SecondTS,
				Keys:           keys,
				ControlSubject: testSubject,
			}))
			Expect(w.Write(frame.NewMulti(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(1, 2, 3),
			}))).To(BeTrue())
			Expect(w.Close()).To(Succeed())
			Expect(apiSvc.Delete(rootCtx(ctx), db, apiframer.DeleteRequest{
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
			client   freighter.ClientStream[
				apiframer.StreamerRequest,
				apiframer.StreamerResponse,
			]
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
			records = channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.JSONT,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Channel.NewWriter(tx).Create(ctx, &records)
			})).To(Succeed())
			other = channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Channel.NewWriter(tx).Create(ctx, &other)
			})).To(Succeed())
			keys := channel.Keys{records.Key(), other.Key()}
			svc := MustSucceed(apiframer.NewService(apiframer.ServiceConfig{
				Namer:       namer,
				DB:          db,
				Framer:      framerSvc,
				Channel:     channelSvc,
				Calculation: svc.Calculation,
				RBAC:        rbacSvc,
				Errors:      errors.NewCodec(),
				User:        userSvc,
				APIKey:      svc.APIKey,
				Password:    svc.Password,
				Rack:        svc.Rack,
				Task:        svc.Task,
				Records: map[channel.Key]signals.Record{
					records.Key(): {Of: func(sample []byte) (resource.ID, error) {
						id, err := strconv.Unquote(string(sample))
						if err != nil {
							return resource.ID{}, err
						}
						return resource.ParseID(id)
					}},
				},
			}))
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
			type streamClient = freighter.ClientStream[
				apiframer.StreamerRequest,
				apiframer.StreamerResponse,
			]
			// stream opens a stream on keys, and returns its client and a channel that
			// receives the error Stream returns.
			stream := func(
				ctx freighter.Context,
				keys channel.Keys,
			) (streamClient, <-chan error) {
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
					calc := createCalculated(ctx, createVirtual(ctx))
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
					readable, secret := createVirtual(ctx), createVirtual(ctx)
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
					first, second := createVirtual(ctx), createVirtual(ctx)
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
		var (
			index channel.Channel
			data  channel.Channel
		)
		BeforeEach(func(ctx SpecContext) {
			index = createIndex(ctx)
			data = channel.Channel{
				Name:       UniqueChannelName(),
				DataType:   telem.Float32T,
				LocalIndex: index.LocalKey,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Channel.NewWriter(tx).Create(ctx, &data)
			})).To(Succeed())
		})
		// write writes two samples of data and their stamps.
		write := func(ctx SpecContext, start telem.TimeStamp) {
			GinkgoHelper()
			keys := channel.Keys{index.Key(), data.Key()}
			w := MustSucceed(framerSvc.OpenWriter(ctx, svcframer.WriterConfig{
				Start:          start,
				Keys:           keys,
				ControlSubject: testSubject,
			}))
			Expect(w.Write(frame.NewMulti(keys, []telem.Series{
				telem.NewSeries([]telem.TimeStamp{start, start + telem.SecondTS}),
				telem.NewSeriesV[float32](1, 2),
			}))).To(BeTrue())
			Expect(w.Close()).To(Succeed())
		}
		// writeOther creates a second data channel of index and writes two samples of
		// it, of data, and their stamps.
		writeOther := func(ctx SpecContext) channel.Channel {
			GinkgoHelper()
			other := channel.Channel{
				Name:       UniqueChannelName(),
				DataType:   telem.Float32T,
				LocalIndex: index.LocalKey,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Channel.NewWriter(tx).Create(ctx, &other)
			})).To(Succeed())
			keys := channel.Keys{index.Key(), data.Key(), other.Key()}
			w := MustSucceed(framerSvc.OpenWriter(ctx, svcframer.WriterConfig{
				Start:          telem.SecondTS,
				Keys:           keys,
				ControlSubject: testSubject,
			}))
			Expect(w.Write(frame.NewMulti(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(1, 2),
				telem.NewSeriesV[float32](1, 2),
				telem.NewSeriesV[float32](3, 4),
			}))).To(BeTrue())
			Expect(w.Close()).To(Succeed())
			return other
		}
		// granted returns a context whose subject may retrieve data and others, and
		// index when withIndex is true.
		granted := func(
			ctx SpecContext,
			withIndex bool,
			others ...channel.Channel,
		) freighter.Context {
			GinkgoHelper()
			keys := append(channel.KeysFromChannels(others), data.Key())
			if withIndex {
				keys = append(keys, index.Key())
			}
			u := createUserGranted(ctx, svcframer.ResourceIDs(keys)...)
			return subjectCtx(ctx, u.ResourceID())
		}
		// read reads req through Read and returns the frame of its first span.
		read := func(ctx freighter.Context, req apiframer.ReadRequest) frame.Frame {
			GinkgoHelper()
			req.TimeRanges = []telem.TimeRange{telem.TimeRangeMax}
			res := MustSucceed(apiSvc.Read(ctx, req))
			iter := MustSucceed(
				res.OpenIterator(ctx, req.Keys, res.TimeRanges[0], nil, false),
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
		// stream streams ch and returns the first frame after a write of data.
		stream := func(
			ctx freighter.Context,
			spec SpecContext,
			ch channel.Channel,
		) frame.Frame {
			GinkgoHelper()
			client, server := freightertestutil.NewStreams[
				apiframer.StreamerRequest,
				apiframer.StreamerResponse,
			](ctx)
			done := make(chan error, 1)
			go func() { done <- apiSvc.Stream(ctx, server) }()
			DeferCleanup(func() {
				Expect(client.CloseSend()).To(Succeed())
				Eventually(done).WithTimeout(5 * time.Second).Should(Receive())
			})
			Expect(client.Send(apiframer.StreamerRequest{
				Keys: channel.Keys{ch.Key()},
			})).To(Succeed())
			Expect(MustSucceed(client.Receive()).Frame.Empty()).To(BeTrue())
			write(spec, 10*telem.SecondTS)
			return MustSucceed(client.Receive()).Frame
		}

		It("Should read the time of a channel whose index the subject may read", func(
			ctx SpecContext,
		) {
			write(ctx, telem.SecondTS)
			fr := read(granted(ctx, true), apiframer.ReadRequest{
				Keys: channel.Keys{data.Key()},
			})
			Expect(fr.KeysSlice()).To(ConsistOf(index.Key(), data.Key()))
		})

		It(
			"Should read a channel untimed when the subject may not read its index",
			func(
				ctx SpecContext,
			) {
				write(ctx, telem.SecondTS)
				fr := read(granted(ctx, false), apiframer.ReadRequest{
					Keys: channel.Keys{data.Key()},
				})
				Expect(fr.KeysSlice()).To(Equal([]channel.Key{data.Key()}))
			},
		)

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
			other := writeOther(ctx)
			fr := read(rootCtx(ctx), apiframer.ReadRequest{
				Keys:        channel.Keys{data.Key(), other.Key()},
				UntimedKeys: channel.Keys{other.Key()},
			})
			Expect(fr.KeysSlice()).
				To(ConsistOf(index.Key(), data.Key(), other.Key()))
		})

		It("Should read untimed each channel of an index the subject may not read",
			func(ctx SpecContext) {
				other := writeOther(ctx)
				u := createUserGranted(
					ctx,
					svcframer.ResourceIDs(channel.Keys{data.Key(), other.Key()})...,
				)
				fr := read(subjectCtx(ctx, u.ResourceID()), apiframer.ReadRequest{
					Keys: channel.Keys{data.Key(), other.Key()},
				})
				Expect(fr.KeysSlice()).To(ConsistOf(data.Key(), other.Key()))
			},
		)

		It(
			"Should iterate the time of a channel whose index the subject may read",
			func(
				ctx SpecContext,
			) {
				write(ctx, telem.SecondTS)
				Expect(iterate(granted(ctx, true), data).KeysSlice()).
					To(ConsistOf(index.Key(), data.Key()))
			},
		)

		It(
			"Should iterate a channel untimed when the subject may not read its index",
			func(
				ctx SpecContext,
			) {
				write(ctx, telem.SecondTS)
				Expect(iterate(granted(ctx, false), data).KeysSlice()).
					To(Equal([]channel.Key{data.Key()}))
			},
		)

		It("Should stream the time of a channel whose index the subject may read", func(
			ctx SpecContext,
		) {
			Expect(stream(granted(ctx, true), ctx, data).KeysSlice()).
				To(ConsistOf(index.Key(), data.Key()))
		})

		It(
			"Should stream a channel untimed when the subject may not read its index",
			func(
				ctx SpecContext,
			) {
				Expect(stream(granted(ctx, false), ctx, data).KeysSlice()).
					To(Equal([]channel.Key{data.Key()}))
			},
		)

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
					return stream(ctx, spec, calc)
				}
			)

			DescribeTable(
				"Should send the time of a calculation whose clock the subject may read",
				func(ctx SpecContext, g get) {
					fr := g(ctx, granted(ctx, true, calc))
					Expect(fr.KeysSlice()).To(ConsistOf(index.Key(), calc.Key()))
				},
				Entry("in a read", readRoute),
				Entry("in an iterator", iterateRoute),
				Entry("in a streamer", streamRoute),
			)

			DescribeTable(
				"Should send a calculation untimed when the subject may not read its "+
					"clock",
				func(ctx SpecContext, g get) {
					fr := g(ctx, granted(ctx, false, calc))
					Expect(fr.KeysSlice()).To(Equal([]channel.Key{calc.Key()}))
				},
				Entry("in a read", readRoute),
				Entry("in an iterator", iterateRoute),
				Entry("in a streamer", streamRoute),
			)

			DescribeTable(
				"Should stream the time of a calculation with no primary only to a "+
					"subject that may read its clock",
				func(ctx SpecContext, withIndex bool) {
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
					want := channel.Keys{calc.Key()}
					if withIndex {
						want = append(want, index.Key())
					}
					fr := stream(granted(ctx, withIndex, calc), ctx, calc)
					Expect(fr.KeysSlice()).To(ConsistOf(want))
				},
				Entry("for a subject that may", true),
				Entry("for a subject that may not", false),
			)

			It("Should refuse a read that includes timestamps when the subject may "+
				"not read the clock of a calculation", func(ctx SpecContext) {
				Expect(apiSvc.Read(granted(ctx, false, calc), apiframer.ReadRequest{
					Keys:               channel.Keys{calc.Key()},
					TimeRanges:         []telem.TimeRange{telem.TimeRangeMax},
					TimestampsIncluded: true,
				})).Error().To(MatchError(access.ErrDenied))
			})

			It("Should mark in the response each calculation that it reads untimed",
				func(ctx SpecContext) {
					req := apiframer.ReadRequest{
						Keys:       channel.Keys{calc.Key()},
						TimeRanges: []telem.TimeRange{telem.TimeRangeMax},
					}
					Expect(MustSucceed(
						apiSvc.Read(granted(ctx, false, calc), req),
					).UntimedKeys).To(Equal(channel.Keys{calc.Key()}))
					req.TimestampsIncluded = true
					Expect(MustSucceed(
						apiSvc.Read(granted(ctx, true, calc), req),
					).UntimedKeys).To(BeEmpty())
				},
			)
		})

		Describe("Calculations with no primary input", func() {
			var other, calc channel.Channel
			BeforeEach(func(ctx SpecContext) {
				other = writeOther(ctx)
				calc = MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.Float32T,
					Expression: fmt.Sprintf("return %s + %s", data.Name, other.Name),
				}))
			})

			It("Should read the time of the calculation for a subject that may not "+
				"read the index of its inputs", func(ctx SpecContext) {
				fr := read(granted(ctx, false, other, calc), apiframer.ReadRequest{
					Keys: channel.Keys{calc.Key()},
				})
				Expect(fr.KeysSlice()).ToNot(ContainElement(index.Key()))
				Expect(fr.Get(calc.Key()).Series).To(HaveLen(1))
				Expect(fr.Get(calc.Key()).Series[0]).To(
					MatchSeriesDataV[float32](4, 6),
				)
				stamps := fr.TimeOf(calc.Key())
				Expect(stamps.Series).To(HaveLen(1))
				Expect(stamps.Series[0]).To(
					MatchSeriesDataV(telem.SecondTS, 2*telem.SecondTS),
				)
			})

			It("Should accept a read of the calculation that includes timestamps",
				func(ctx SpecContext) {
					reader := granted(ctx, false, other, calc)
					Expect(MustSucceed(apiSvc.Read(reader, apiframer.ReadRequest{
						Keys:               channel.Keys{calc.Key()},
						TimeRanges:         []telem.TimeRange{telem.TimeRangeMax},
						TimestampsIncluded: true,
					})).UntimedKeys).To(BeEmpty())
				},
			)
		})

		Describe("Calculations of a channel with no index", func() {
			var calc channel.Channel
			BeforeEach(func(ctx SpecContext) {
				data = channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.Float32T,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.Channel.NewWriter(tx).Create(ctx, &data)
				})).To(Succeed())
				calc = createCalculated(ctx, data)
				w := MustSucceed(framerSvc.OpenWriter(ctx, svcframer.WriterConfig{
					Start:          telem.SecondTS,
					Keys:           channel.Keys{data.Key()},
					ControlSubject: testSubject,
				}))
				Expect(w.Write(frame.NewMulti(
					channel.Keys{w.Clocks()[data.Key()], data.Key()},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(1, 2),
						telem.NewSeriesV[float32](1, 2),
					},
				))).To(BeTrue())
				Expect(w.Close()).To(Succeed())
			})
			reader := func(ctx SpecContext) freighter.Context {
				GinkgoHelper()
				return readerCtx(ctx, data, calc)
			}

			It("Should read the time of the calculation for a subject that may read "+
				"only it and its input", func(ctx SpecContext) {
				fr := read(reader(ctx), apiframer.ReadRequest{
					Keys: channel.Keys{calc.Key()},
				})
				stamps := fr.TimeOf(calc.Key())
				Expect(stamps.Series).To(HaveLen(1))
				Expect(stamps.Series[0]).To(
					MatchSeriesDataV(telem.SecondTS, 2*telem.SecondTS),
				)
			})

			It("Should accept a read of the calculation that includes timestamps", func(
				ctx SpecContext,
			) {
				Expect(MustSucceed(apiSvc.Read(reader(ctx), apiframer.ReadRequest{
					Keys:               channel.Keys{calc.Key()},
					TimeRanges:         []telem.TimeRange{telem.TimeRangeMax},
					TimestampsIncluded: true,
				})).UntimedKeys).To(BeEmpty())
			})
		})

		Describe("Calculations of a virtual channel with an index", func() {
			var calc, nested channel.Channel
			BeforeEach(func(ctx SpecContext) {
				index = channel.Channel{
					Name:        UniqueChannelName(),
					DataType:    telem.TimestampT,
					IsIndex:     true,
					Virtual:     true,
					Leaseholder: node.KeyFree,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					w := svc.Channel.NewWriter(tx)
					if err := w.Create(ctx, &index); err != nil {
						return err
					}
					data = channel.Channel{
						Name:        UniqueChannelName(),
						DataType:    telem.Float32T,
						Virtual:     true,
						Leaseholder: node.KeyFree,
						LocalIndex:  index.LocalKey,
					}
					return w.Create(ctx, &data)
				})).To(Succeed())
				calc = createCalculated(ctx, data)
				nested = createCalculated(ctx, calc)
			})

			DescribeTable(
				"Should stream the time only to a subject that may read the index",
				func(ctx SpecContext, withIndex, ofNested bool) {
					ch := calc
					if ofNested {
						ch = nested
					}
					want := channel.Keys{ch.Key()}
					if withIndex {
						want = append(want, index.Key())
					}
					fr := stream(granted(ctx, withIndex, calc, nested), ctx, ch)
					Expect(fr.KeysSlice()).To(ConsistOf(want))
				},
				Entry("for a subject that may", true, false),
				Entry("for a subject that may not", false, false),
				Entry("of a nested calculation, for a subject that may", true, true),
				Entry(
					"of a nested calculation, for a subject that may not", false, true,
				),
			)
		})

		It(
			"Should stream a key update's channel untimed when its index is denied",
			func(
				ctx SpecContext,
			) {
				other := createVirtual(ctx)
				sCtx := readerCtx(ctx, other, data)
				client, server := freightertestutil.NewStreams[
					apiframer.StreamerRequest,
					apiframer.StreamerResponse,
				](sCtx)
				done := make(chan error, 1)
				go func() { done <- apiSvc.Stream(sCtx, server) }()
				DeferCleanup(func() {
					Expect(client.CloseSend()).To(Succeed())
					Eventually(done).WithTimeout(5 * time.Second).Should(Receive())
				})
				Expect(client.Send(apiframer.StreamerRequest{
					Keys: channel.Keys{other.Key()},
				})).To(Succeed())
				Expect(MustSucceed(client.Receive()).Frame.Empty()).To(BeTrue())
				Expect(client.Send(apiframer.StreamerRequest{
					Keys:         channel.Keys{other.Key(), data.Key()},
					AckRequested: true,
				})).To(Succeed())
				Expect(MustSucceed(client.Receive()).Ack).To(BeTrue())
				write(ctx, 10*telem.SecondTS)
				Expect(MustSucceed(client.Receive()).Frame.KeysSlice()).
					To(Equal([]channel.Key{data.Key()}))
			},
		)
	})
})
