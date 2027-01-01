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
	"fmt"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/freighter"
	freightertestutil "github.com/synnaxlabs/freighter/testutil"
	"github.com/synnaxlabs/gorp"
	apiframer "github.com/synnaxlabs/synnax/pkg/api/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	svcframer "github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Writer time groups", func() {
	type clientStream = freighter.ClientStream[
		apiframer.WriterRequest,
		apiframer.WriterResponse,
	]
	var (
		st      storagetestutil.Layer
		nodeDB  *gorp.DB
		l       *service.Layer
		api     *apiframer.Service
		a, b, c channel.Channel
	)
	BeforeEach(func(ctx SpecContext) {
		st = DeferClose(storagetestutil.OpenLayer(
			GinkgoT().Context(),
			storage.LayerConfig{ClockKeys: countingClockKeys()},
		))
		node := testutil.NewNode(ctx, distribution.LayerConfig{Storage: st.Layer})
		nodeDB = node.DB
		l = MustOpenContext(layer.Open(ctx, node))
		StartRun(l.Framer.Run)
		api = openService(l, nodeDB, apiframer.ServiceConfig{
			Errors: errors.NewCodec(
				auth.ErrorProvider(),
				validate.ErrorProvider(),
			),
		})
		create := func() channel.Channel {
			GinkgoHelper()
			ch := channel.Channel{Name: UniqueChannelName(), DataType: telem.Int64T}
			Expect(nodeDB.WithTx(ctx, func(tx gorp.Tx) error {
				return l.Channel.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			return ch
		}
		a, b, c = create(), create(), create()
	})

	// open sends the open command of cfg through the API for a user that may create
	// creatable and retrieve retrievable. It returns the client stream and the error
	// that the writer returns.
	open := func(
		ctx SpecContext,
		cfg apiframer.WriterConfig,
		creatable []channel.Channel,
		retrievable ...channel.Channel,
	) (clientStream, chan error) {
		GinkgoHelper()
		u := MustSucceed(rbactestutil.CreateUser(
			ctx, nodeDB, l.RBAC, l.User,
			user.User{Name: "time-groups-" + uuid.New().String()},
		))
		// The namer names the channels whose records the subject may retrieve.
		grant := func(action access.Action, chs []channel.Channel) {
			GinkgoHelper()
			if len(chs) == 0 {
				return
			}
			keys := channel.KeysFromChannels(chs)
			MustSucceed(rbactestutil.Grant(
				ctx, nodeDB, l.RBAC, l.User, u.Key,
				[]access.Action{action},
				append(
					svcframer.ResourceIDs(keys),
					channel.ResourceIDsFromKeys(keys)...,
				)...,
			))
		}
		grant(access.ActionCreate, creatable)
		grant(access.ActionRetrieve, append(creatable, retrievable...))
		client, server := freightertestutil.NewStreams[
			apiframer.WriterRequest,
			apiframer.WriterResponse,
		](ctx)
		done := make(chan error, 1)
		go func() { done <- api.Write(subjectCtx(ctx, u.ResourceID()), server) }()
		if cfg.Start.IsZero() && !cfg.ArrivalTimed {
			cfg.Start = 10 * telem.SecondTS
		}
		cfg.ControlSubject = control.WriterSubject{Name: "time groups"}
		Expect(client.Send(ctx, apiframer.WriterRequest{Config: cfg})).To(Succeed())
		return client, done
	}
	// opened checks that the open succeeded and returns its reply.
	opened := func(ctx SpecContext, client clientStream) apiframer.WriterResponse {
		GinkgoHelper()
		return MustSucceed(client.Receive(ctx))
	}
	closeWriter := func(client clientStream, done chan error) {
		GinkgoHelper()
		Expect(client.CloseSend()).To(Succeed())
		Eventually(done).WithTimeout(5 * time.Second).Should(Receive(BeNil()))
	}
	write := func(
		ctx SpecContext,
		client clientStream,
		keys channel.Keys,
		series ...telem.Series,
	) {
		GinkgoHelper()
		Expect(client.Send(ctx, apiframer.WriterRequest{
			Command: apiframer.WriterCommandWrite,
			Frame:   frame.NewMulti(keys, series),
		})).To(Succeed())
	}
	commit := func(ctx SpecContext, client clientStream) {
		GinkgoHelper()
		Expect(client.Send(ctx, apiframer.WriterRequest{
			Command: apiframer.WriterCommandCommit,
		})).To(Succeed())
		Expect(client.Receive(ctx)).To(And(
			HaveField("Command", apiframer.WriterCommandCommit),
			HaveField("Err", Equal(errors.Payload{Type: errors.TypeNil})),
		))
	}
	// writeSource writes c, the source of time_of writers, at the seconds s, and
	// returns the clock of its samples.
	writeSource := func(ctx SpecContext, s ...telem.TimeStamp) channel.Key {
		GinkgoHelper()
		client, done := open(ctx, apiframer.WriterConfig{
			Keys:  channel.Keys{c.Key()},
			Start: s[0] * telem.SecondTS,
		}, []channel.Channel{c})
		clock := opened(ctx, client).Clocks[0]
		write(
			ctx,
			client,
			channel.Keys{clock, c.Key()},
			telem.NewSeriesSecondsTSV(s...),
			telem.NewSeries(make([]int64, len(s))),
		)
		commit(ctx, client)
		closeWriter(client, done)
		return clock
	}
	stored := func(ctx SpecContext, k channel.Key) []byte {
		GinkgoHelper()
		key := cesium.ChannelKey(k)
		return DataOf(MustSucceed(st.TS.Read(ctx, telem.TimeRangeMax, key)).Get(key))
	}

	It("Should reply with the clock of each group, in the order of the groups", func(
		ctx SpecContext,
	) {
		client, done := open(ctx, apiframer.WriterConfig{
			Keys:       channel.Keys{a.Key(), b.Key(), c.Key()},
			TimeGroups: []channel.Keys{{b.Key()}, {c.Key()}, {a.Key()}},
		}, []channel.Channel{a, b, c})
		clocks := opened(ctx, client).Clocks
		Expect(clocks).To(HaveLen(3))
		Expect(clocks.Unique()).To(HaveLen(3))
		// Each group has a length of its own, so time under the clock of another group
		// fails the write.
		write(
			ctx,
			client,
			channel.Keys{clocks[0], b.Key(), clocks[1], c.Key(), clocks[2], a.Key()},
			telem.NewSeriesSecondsTSV(10),
			telem.NewSeriesV[int64](1),
			telem.NewSeriesSecondsTSV(20, 21),
			telem.NewSeriesV[int64](2, 3),
			telem.NewSeriesSecondsTSV(30, 31, 32),
			telem.NewSeriesV[int64](4, 5, 6),
		)
		commit(ctx, client)
		closeWriter(client, done)
		Expect(stored(ctx, clocks[0])).To(Equal(telem.NewSeriesSecondsTSV(10).Data))
		Expect(stored(ctx, clocks[1])).To(Equal(
			telem.NewSeriesSecondsTSV(20, 21).Data,
		))
		Expect(stored(ctx, clocks[2])).To(Equal(
			telem.NewSeriesSecondsTSV(30, 31, 32).Data,
		))
	})

	It("Should store the channels of a group at the time under its clock", func(
		ctx SpecContext,
	) {
		client, done := open(ctx, apiframer.WriterConfig{
			Keys:       channel.Keys{a.Key(), b.Key(), c.Key()},
			TimeGroups: []channel.Keys{{a.Key(), b.Key(), c.Key()}},
		}, []channel.Channel{a, b, c})
		clocks := opened(ctx, client).Clocks
		Expect(clocks).To(HaveLen(1))
		write(
			ctx,
			client,
			channel.Keys{clocks[0], a.Key(), b.Key(), c.Key()},
			telem.NewSeriesSecondsTSV(10, 11),
			telem.NewSeriesV[int64](1, 2),
			telem.NewSeriesV[int64](3, 4),
			telem.NewSeriesV[int64](5, 6),
		)
		commit(ctx, client)
		closeWriter(client, done)
		Expect(stored(ctx, clocks[0])).
			To(Equal(telem.NewSeriesSecondsTSV(10, 11).Data))
		Expect(stored(ctx, a.Key())).To(Equal(telem.NewSeriesV[int64](1, 2).Data))
		Expect(stored(ctx, b.Key())).To(Equal(telem.NewSeriesV[int64](3, 4).Data))
		Expect(stored(ctx, c.Key())).To(Equal(telem.NewSeriesV[int64](5, 6).Data))
	})

	It("Should stop a write of part of a group with an error that names its "+
		"channels", func(ctx SpecContext) {
		client, done := open(ctx, apiframer.WriterConfig{
			Keys:       channel.Keys{a.Key(), b.Key(), c.Key()},
			TimeGroups: []channel.Keys{{a.Key(), b.Key()}, {c.Key()}},
		}, []channel.Channel{a, b, c})
		clocks := opened(ctx, client).Clocks
		write(
			ctx,
			client,
			channel.Keys{clocks[0], a.Key()},
			telem.NewSeriesSecondsTSV(10),
			telem.NewSeriesV[int64](1),
		)
		Expect(MustSucceed(client.Receive(ctx)).Err.Data).To(ContainSubstring(
			"channel %q: is in the write: channel %q: is not in the write. A "+
				"write holds all or none of the channels of a time group.",
			a.Name, b.Name,
		))
		Expect(client.CloseSend()).To(Succeed())
		Eventually(done).WithTimeout(5 * time.Second).
			Should(Receive(MatchError(validate.ErrValidation)))
	})

	DescribeTable(
		"Should fail an open whose time does not fit its channels",
		func(
			ctx SpecContext,
			cfg func() apiframer.WriterConfig,
			msg func() string,
		) {
			_, done := open(ctx, cfg(), []channel.Channel{a, b, c})
			Eventually(done).WithTimeout(5 * time.Second).Should(Receive(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(msg())),
			)))
		},
		Entry("a channel twice in one group", func() apiframer.WriterConfig {
			return apiframer.WriterConfig{
				Keys:       channel.Keys{a.Key()},
				TimeGroups: []channel.Keys{{a.Key(), a.Key()}},
			}
		}, func() string {
			return fmt.Sprintf(
				"time_groups.0: channel %q: is twice in time group 0",
				a.Name,
			)
		}),
		Entry("a stored channel in no group", func() apiframer.WriterConfig {
			return apiframer.WriterConfig{
				Keys:       channel.Keys{a.Key(), b.Key()},
				TimeGroups: []channel.Keys{{a.Key()}},
			}
		}, func() string {
			return fmt.Sprintf(
				"time_groups: channel %q: is in no time group. Each stored channel "+
					"of the writer is in exactly one time group.",
				b.Name,
			)
		}),
	)

	Describe("Access", func() {
		DescribeTable(
			"Should open a writer for a subject that may create only its channels",
			func(ctx SpecContext, cfg func() apiframer.WriterConfig) {
				client, done := open(ctx, cfg(), []channel.Channel{a})
				Expect(opened(ctx, client).Clocks).To(HaveLen(1))
				closeWriter(client, done)
			},
			Entry("with no groups", func() apiframer.WriterConfig {
				return apiframer.WriterConfig{Keys: channel.Keys{a.Key()}}
			}),
			Entry("with time_groups", func() apiframer.WriterConfig {
				return apiframer.WriterConfig{
					Keys:       channel.Keys{a.Key()},
					TimeGroups: []channel.Keys{{a.Key()}},
				}
			}),
			Entry("with arrival_timed", func() apiframer.WriterConfig {
				return apiframer.WriterConfig{
					Keys:         channel.Keys{a.Key()},
					ArrivalTimed: true,
				}
			}),
		)

		It("Should deny a time_of open when the subject may not retrieve the source",
			func(ctx SpecContext) {
				writeSource(ctx, 10)
				_, done := open(ctx, apiframer.WriterConfig{
					Keys:   channel.Keys{b.Key()},
					TimeOf: c.Key(),
				}, []channel.Channel{b})
				Eventually(done).WithTimeout(5 * time.Second).
					Should(Receive(MatchError(access.ErrDenied)))
			})

		It("Should open a time_of writer when the subject may retrieve the source, "+
			"and store its samples at the stamps of the source",
			func(ctx SpecContext) {
				writeSource(ctx, 10, 11, 12)
				client, done := open(ctx, apiframer.WriterConfig{
					Keys:   channel.Keys{b.Key()},
					TimeOf: c.Key(),
					Start:  11 * telem.SecondTS,
				}, []channel.Channel{b}, c)
				clock := opened(ctx, client).Clocks[0]
				write(
					ctx,
					client,
					channel.Keys{clock, b.Key()},
					telem.NewSeriesSecondsTSV(11, 12),
					telem.NewSeriesV[int64](1, 2),
				)
				commit(ctx, client)
				closeWriter(client, done)
				key := cesium.ChannelKey(b.Key())
				series := MustSucceed(st.TS.Read(ctx, telem.TimeRangeMax, key)).
					Get(key).Series
				Expect(series).To(HaveLen(1))
				Expect(series[0].Data).To(Equal(telem.NewSeriesV[int64](1, 2).Data))
				Expect(series[0].TimeRange).To(Equal(
					(11 * telem.SecondTS).Range(12*telem.SecondTS + 1),
				))
			})
	})

	Describe("Writes over stored data", func() {
		BeforeEach(func(ctx SpecContext) { writeSource(ctx, 10, 12) })

		It("Should name the channel and the dates in the error of a write", func(
			ctx SpecContext,
		) {
			client, done := open(ctx, apiframer.WriterConfig{
				Keys:             channel.Keys{c.Key()},
				Start:            5 * telem.SecondTS,
				EnableAutoCommit: true,
			}, []channel.Channel{c})
			write(
				ctx,
				client,
				channel.Keys{opened(ctx, client).Clocks[0], c.Key()},
				telem.NewSeriesSecondsTSV(9, 11),
				telem.NewSeriesV[int64](1, 2),
			)
			Expect(MustSucceed(client.Receive(ctx)).Err.Data).To(HavePrefix(
				"channel %q: commit from 1970-01-01T00:00:09Z to 1970-01-01T00:00:11Z "+
					"overlaps its stored data from 1970-01-01T00:00:10Z to "+
					"1970-01-01T00:00:12Z: write conflict",
				c.Name,
			))
			Expect(client.CloseSend()).To(Succeed())
			Eventually(done).WithTimeout(5 * time.Second).
				Should(Receive(MatchError(validate.ErrValidation)))
		})

		It("Should name the channel and the dates in the error of an open", func(
			ctx SpecContext,
		) {
			_, done := open(ctx, apiframer.WriterConfig{
				Keys:  channel.Keys{c.Key()},
				Start: 11 * telem.SecondTS,
			}, []channel.Channel{c})
			var err error
			Eventually(done).WithTimeout(5 * time.Second).Should(Receive(&err))
			// The API layer names the channels of the error that ends a stream.
			Expect(l.Channel.NameErrors(ctx, err, nil)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(HavePrefix(
					"channel %q: writer starts at 1970-01-01T00:00:11Z, inside its "+
						"stored data from 1970-01-01T00:00:10Z to 1970-01-01T00:00:12Z",
					c.Name,
				)),
			))
		})
	})

	Describe("Kinds of time", func() {
		It("Should stop an arrival_timed write that holds time", func(
			ctx SpecContext,
		) {
			client, done := open(ctx, apiframer.WriterConfig{
				Keys:         channel.Keys{a.Key()},
				ArrivalTimed: true,
			}, []channel.Channel{a})
			clock := opened(ctx, client).Clocks[0]
			write(
				ctx,
				client,
				channel.Keys{clock, a.Key()},
				telem.NewSeriesSecondsTSV(10),
				telem.NewSeriesV[int64](1),
			)
			Expect(MustSucceed(client.Receive(ctx)).Err.Data).To(ContainSubstring(
				`channel %q: takes its time on arrival, so a write cannot hold "time"`,
				a.Name,
			))
			Expect(client.CloseSend()).To(Succeed())
			Eventually(done).WithTimeout(5 * time.Second).
				Should(Receive(MatchError(validate.ErrValidation)))
		})

		It("Should fail a time_of open whose start is not a sample of the source "+
			"with an error of time_of that names the source", func(ctx SpecContext) {
			writeSource(ctx, 10, 11)
			_, done := open(ctx, apiframer.WriterConfig{
				Keys:   channel.Keys{b.Key()},
				TimeOf: c.Key(),
				Start:  20 * telem.SecondTS,
			}, []channel.Channel{b}, c)
			Eventually(done).WithTimeout(5 * time.Second).Should(Receive(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(func(err error) bool {
					return errors.Is(err, cesium.ErrNoSampleAtStart)
				}, "is cesium.ErrNoSampleAtStart"),
				WithTransform(func(err error) []string {
					return MustBeOK(errors.AsType[validate.PathError](err)).Path
				}, Equal([]string{"time_of"})),
				MatchError(ContainSubstring(
					"time_of: channel %q: has no stored sample at the start. A writer "+
						"with time_of starts at a stored sample of that channel.",
					c.Name,
				)),
			)))
		})

		DescribeTable(
			"Should stop a time_of write whose samples have no stamp of the "+
				"source, and store nothing",
			func(
				ctx SpecContext,
				withTime bool,
				message string,
			) {
				source := writeSource(ctx, 10, 11)
				client, done := open(ctx, apiframer.WriterConfig{
					Keys:   channel.Keys{b.Key()},
					TimeOf: c.Key(),
				}, []channel.Channel{b}, c)
				clocks := opened(ctx, client).Clocks
				Expect(clocks).To(HaveLen(1))
				fr := frame.NewUnary(b.Key(), telem.NewSeriesV[int64](1, 2))
				if withTime {
					fr = fr.Append(clocks[0], telem.NewSeriesSecondsTSV(11, 12))
				}
				Expect(client.Send(ctx, apiframer.WriterRequest{
					Command: apiframer.WriterCommandWrite,
					Frame:   fr,
				})).To(Succeed())
				Expect(MustSucceed(client.Receive(ctx)).Err).To(And(
					HaveField("Type", "sy.validation"),
					HaveField("Data", ContainSubstring(message, b.Name, c.Name)),
				))
				Expect(client.CloseSend()).To(Succeed())
				Eventually(done).WithTimeout(5 * time.Second).
					Should(Receive(MatchError(validate.ErrValidation)))
				Expect(stored(ctx, b.Key())).To(BeEmpty())
				Expect(
					stored(ctx, source),
				).To(Equal(telem.NewSeriesSecondsTSV(10, 11).Data))
			},
			Entry(
				"with no time",
				false,
				`channel %q: has no time in the write. Add the `+
					`"time" of each sample, as you read it from the time_of channel: `+
					"channel %q",
				SpecTimeout(30*time.Second),
			),
			Entry("at a time after the last sample", true,
				"channel %q: time: channel %q: has no stored sample at "+
					(12*telem.SecondTS).String(), SpecTimeout(30*time.Second)),
		)

		It("Should stamp an arrival_timed write on arrival", func(ctx SpecContext) {
			client, done := open(ctx, apiframer.WriterConfig{
				Keys:         channel.Keys{a.Key()},
				ArrivalTimed: true,
			}, []channel.Channel{a})
			clock := opened(ctx, client).Clocks[0]
			before := telem.Now()
			write(ctx, client, channel.Keys{a.Key()}, telem.NewSeriesV[int64](1, 2))
			commit(ctx, client)
			after := telem.Now()
			closeWriter(client, done)
			stamps := telem.Series{DataType: telem.TimestampT, Data: stored(ctx, clock)}
			Expect(stamps.Unmarshal[telem.TimeStamp]()).To(HaveExactElements(
				And(BeNumerically(">=", before), BeNumerically("<=", after)),
				And(BeNumerically(">=", before), BeNumerically("<=", after+1)),
			))
		})
	})
})
