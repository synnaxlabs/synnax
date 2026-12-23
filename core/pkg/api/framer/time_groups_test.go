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
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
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
		st     storagetestutil.Layer
		nodeDB *gorp.DB
		l      *service.Layer
		api    *apiframer.Service
		// i1 and i2 are index channels. a is a data channel of i1, and b and c are
		// data channels of i2.
		i1, i2, a, b, c channel.Channel
	)
	BeforeEach(func(ctx SpecContext) {
		st = DeferClose(storagetestutil.OpenLayer(
			GinkgoT().Context(),
			storage.LayerConfig{},
		))
		node := testutil.NewNode(ctx, distribution.LayerConfig{Storage: st.Layer})
		nodeDB = node.DB
		l = MustOpenContext(layer.Open(ctx, node))
		StartRun(l.Framer.Run)
		api = MustSucceed(apiframer.NewService(apiframer.ServiceConfig{
			Namer: MustSucceed(apichannel.NewNamer(apichannel.NamerConfig{
				DB:      nodeDB,
				Channel: l.Channel,
				RBAC:    l.RBAC,
			})),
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
		create := func(ch channel.Channel) channel.Channel {
			GinkgoHelper()
			ch.Name = UniqueChannelName()
			Expect(nodeDB.WithTx(ctx, func(tx gorp.Tx) error {
				return l.Channel.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			return ch
		}
		index := func() channel.Channel {
			return create(channel.Channel{DataType: telem.TimestampT, IsIndex: true})
		}
		data := func(idx channel.Channel) channel.Channel {
			return create(
				channel.Channel{DataType: telem.Int64T, LocalIndex: idx.LocalKey},
			)
		}
		i1, i2 = index(), index()
		a, b, c = data(i1), data(i2), data(i2)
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
		cfg.ControlSubject = control.Subject{Name: "time groups"}
		Expect(client.Send(apiframer.WriterRequest{Config: cfg})).To(Succeed())
		return client, done
	}
	// opened checks that the open succeeded and returns its reply.
	opened := func(client clientStream) apiframer.WriterResponse {
		GinkgoHelper()
		return MustSucceed(client.Receive())
	}
	closeWriter := func(client clientStream, done chan error) {
		GinkgoHelper()
		Expect(client.CloseSend()).To(Succeed())
		Eventually(done).WithTimeout(5 * time.Second).Should(Receive(BeNil()))
	}
	write := func(client clientStream, keys channel.Keys, series ...telem.Series) {
		GinkgoHelper()
		Expect(client.Send(apiframer.WriterRequest{
			Command: apiframer.WriterCommandWrite,
			Frame:   frame.NewMulti(keys, series),
		})).To(Succeed())
	}
	commit := func(client clientStream) {
		GinkgoHelper()
		Expect(client.Send(apiframer.WriterRequest{
			Command: apiframer.WriterCommandCommit,
		})).To(Succeed())
		Expect(client.Receive()).To(And(
			HaveField("Command", apiframer.WriterCommandCommit),
			HaveField("Err", Equal(errors.Payload{Type: errors.TypeNil})),
		))
	}
	// writeSource writes c, the source of time_of writers, at the seconds s under i2.
	writeSource := func(ctx SpecContext, s ...telem.TimeStamp) {
		GinkgoHelper()
		client, done := open(ctx, apiframer.WriterConfig{
			Keys:  channel.Keys{i2.Key(), c.Key()},
			Start: s[0] * telem.SecondTS,
		}, []channel.Channel{c, i2})
		opened(client)
		v := make([]int64, len(s))
		write(
			client,
			channel.Keys{i2.Key(), c.Key()},
			telem.NewSeriesSecondsTSV(s...),
			telem.NewSeries(v),
		)
		commit(client)
		closeWriter(client, done)
	}
	stored := func(ctx SpecContext, ch channel.Channel) []byte {
		GinkgoHelper()
		key := cesium.ChannelKey(ch.Key())
		return DataOf(MustSucceed(st.TS.Read(ctx, telem.TimeRangeMax, key)).Get(key))
	}

	It("Should reply with the clock of each group, in the order of the groups", func(
		ctx SpecContext,
	) {
		client, done := open(ctx, apiframer.WriterConfig{
			Keys:       channel.Keys{a.Key(), b.Key(), c.Key()},
			TimeGroups: []channel.Keys{{b.Key()}, {c.Key()}, {a.Key()}},
		}, []channel.Channel{a, b, c, i1, i2})
		Expect(opened(client).Clocks).To(Equal(
			channel.Keys{i2.Key(), i2.Key(), i1.Key()},
		))
		closeWriter(client, done)
	})

	It("Should write the time of a group under its clock and copy it under each "+
		"other index of the group", func(ctx SpecContext) {
		client, done := open(ctx, apiframer.WriterConfig{
			Keys:       channel.Keys{a.Key(), b.Key(), c.Key()},
			TimeGroups: []channel.Keys{{a.Key(), b.Key(), c.Key()}},
		}, []channel.Channel{a, b, c, i1, i2})
		Expect(opened(client).Clocks).To(Equal(channel.Keys{i1.Key()}))
		write(
			client,
			channel.Keys{i1.Key(), a.Key(), b.Key(), c.Key()},
			telem.NewSeriesSecondsTSV(10, 11),
			telem.NewSeriesV[int64](1, 2),
			telem.NewSeriesV[int64](3, 4),
			telem.NewSeriesV[int64](5, 6),
		)
		commit(client)
		closeWriter(client, done)
		stamps := telem.NewSeriesSecondsTSV(10, 11).Data
		Expect(stored(ctx, i1)).To(Equal(stamps))
		Expect(stored(ctx, i2)).To(Equal(stamps))
		Expect(stored(ctx, c)).To(Equal(telem.NewSeriesV[int64](5, 6).Data))
	})

	It("Should store a channel with an index that is in no group on its index",
		func(ctx SpecContext) {
			client, done := open(ctx, apiframer.WriterConfig{
				Keys:       channel.Keys{a.Key(), b.Key()},
				TimeGroups: []channel.Keys{{a.Key()}},
			}, []channel.Channel{a, b, i1, i2})
			opened(client)
			write(
				client,
				channel.Keys{i2.Key(), b.Key()},
				telem.NewSeriesSecondsTSV(10),
				telem.NewSeriesV[int64](7),
			)
			commit(client)
			closeWriter(client, done)
			Expect(stored(ctx, b)).To(Equal(telem.NewSeriesV[int64](7).Data))
			Expect(stored(ctx, i2)).To(Equal(telem.NewSeriesSecondsTSV(10).Data))
		})

	It("Should stop a write of part of a group with an error that names its "+
		"channels", func(ctx SpecContext) {
		client, done := open(ctx, apiframer.WriterConfig{
			Keys:       channel.Keys{a.Key(), b.Key(), c.Key()},
			TimeGroups: []channel.Keys{{a.Key(), b.Key()}, {c.Key()}},
		}, []channel.Channel{a, b, c, i1, i2})
		opened(client)
		write(
			client,
			channel.Keys{i1.Key(), a.Key()},
			telem.NewSeriesSecondsTSV(10),
			telem.NewSeriesV[int64](1),
		)
		Expect(MustSucceed(client.Receive()).Err.Data).To(ContainSubstring(
			"channel %q: is in the write: channel %q: is not in the write. A "+
				"write holds all or none of the channels of a time group",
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
			_, done := open(ctx, cfg(), []channel.Channel{a, b, c, i1, i2})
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
		Entry("an index in a group", func() apiframer.WriterConfig {
			return apiframer.WriterConfig{
				Keys:       channel.Keys{i1.Key(), a.Key()},
				TimeGroups: []channel.Keys{{a.Key()}, {i1.Key()}},
			}
		}, func() string {
			return fmt.Sprintf(
				"time_groups.1: channel %q: is an index channel. It times its "+
					"group, so it is in no time group. An index channel in keys and "+
					"in no group is valid",
				i1.Name,
			)
		}),
		Entry("auto_index with groups", func() apiframer.WriterConfig {
			return apiframer.WriterConfig{
				Keys:       channel.Keys{a.Key()},
				AutoIndex:  true,
				TimeGroups: []channel.Keys{{a.Key()}},
			}
		}, func() string {
			return "time_groups: a writer takes one kind of time: supplied, " +
				"arrival_timed, or time_of"
		}),
	)

	Describe("Access", func() {
		It("Should deny an open with groups when the subject may not create the "+
			"index of a group", func(ctx SpecContext) {
			_, done := open(ctx, apiframer.WriterConfig{
				Keys:       channel.Keys{a.Key()},
				TimeGroups: []channel.Keys{{a.Key()}},
			}, []channel.Channel{a})
			Eventually(done).WithTimeout(5 * time.Second).
				Should(Receive(MatchError(access.ErrDenied)))
		})

		It("Should open the same writer with no groups", func(ctx SpecContext) {
			client, done := open(ctx, apiframer.WriterConfig{
				Keys: channel.Keys{a.Key()},
			}, []channel.Channel{a})
			Expect(opened(client).Clocks).To(BeEmpty())
			closeWriter(client, done)
		})

		It("Should deny an arrival_timed open when the subject may not create the "+
			"index", func(ctx SpecContext) {
			_, done := open(ctx, apiframer.WriterConfig{
				Keys:         channel.Keys{a.Key()},
				ArrivalTimed: true,
			}, []channel.Channel{a})
			Eventually(done).WithTimeout(5 * time.Second).
				Should(Receive(MatchError(access.ErrDenied)))
		})

		It("Should deny a time_of open when the subject may not retrieve the index "+
			"of the source", func(ctx SpecContext) {
			source := c
			_, done := open(ctx, apiframer.WriterConfig{
				Keys:   channel.Keys{b.Key()},
				TimeOf: source.Key(),
			}, []channel.Channel{b}, source)
			Eventually(done).WithTimeout(5 * time.Second).
				Should(Receive(MatchError(access.ErrDenied)))
		})

		It("Should open a time_of writer when the subject may retrieve the source "+
			"and its index, and store its samples at the stamps of the source",
			func(ctx SpecContext) {
				writeSource(ctx, 10, 11, 12)
				client, done := open(ctx, apiframer.WriterConfig{
					Keys:   channel.Keys{b.Key()},
					TimeOf: c.Key(),
					Start:  11 * telem.SecondTS,
				}, []channel.Channel{b}, c, i2)
				opened(client)
				write(client, channel.Keys{b.Key()}, telem.NewSeriesV[int64](1, 2))
				commit(client)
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

	Describe("Kinds of time", func() {
		It("Should keep the stamps that an auto_index write holds", func(
			ctx SpecContext,
		) {
			client, done := open(ctx, apiframer.WriterConfig{
				Keys:      channel.Keys{i1.Key(), a.Key()},
				AutoIndex: true,
			}, []channel.Channel{a, i1})
			opened(client)
			write(
				client,
				channel.Keys{i1.Key(), a.Key()},
				telem.NewSeriesSecondsTSV(10, 11),
				telem.NewSeriesV[int64](1, 2),
			)
			commit(client)
			closeWriter(client, done)
			Expect(stored(ctx, i1)).To(Equal(telem.NewSeriesSecondsTSV(10, 11).Data))
		})

		It("Should stop an arrival_timed write that holds time", func(
			ctx SpecContext,
		) {
			client, done := open(ctx, apiframer.WriterConfig{
				Keys:         channel.Keys{i1.Key(), a.Key()},
				ArrivalTimed: true,
			}, []channel.Channel{a, i1})
			opened(client)
			write(
				client,
				channel.Keys{i1.Key(), a.Key()},
				telem.NewSeriesSecondsTSV(10),
				telem.NewSeriesV[int64](1),
			)
			Expect(MustSucceed(client.Receive()).Err.Data).To(ContainSubstring(
				`channel %q: is time, and the writer takes its time on arrival, so `+
					`a write cannot hold "time"`,
				i1.Name,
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
			}, []channel.Channel{b}, c, i2)
			Eventually(done).WithTimeout(5 * time.Second).Should(Receive(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(func(err error) bool {
					return errors.Is(err, cesium.ErrNoSampleAtStart)
				}, "is cesium.ErrNoSampleAtStart"),
				WithTransform(func(err error) []string {
					return MustBeOk(errors.AsType[validate.PathError](err)).Path
				}, Equal([]string{"time_of"})),
				MatchError(ContainSubstring(
					"time_of: channel %q: has no sample at the start. A writer with "+
						"time_of starts at a sample of that channel",
					c.Name,
				)),
			)))
		})

		DescribeTable("Should stop a time_of write that holds time, and store "+
			"nothing", func(ctx SpecContext, withData bool) {
			writeSource(ctx, 10, 11)
			client, done := open(ctx, apiframer.WriterConfig{
				Keys:   channel.Keys{b.Key()},
				TimeOf: c.Key(),
			}, []channel.Channel{b, i2}, c)
			opened(client)
			fr := frame.NewUnary(i2.Key(), telem.NewSeriesSecondsTSV(10))
			if withData {
				fr = fr.Append(b.Key(), telem.NewSeriesV[int64](1))
			}
			Expect(client.Send(apiframer.WriterRequest{
				Command: apiframer.WriterCommandWrite,
				Frame:   fr,
			})).To(Succeed())
			Expect(MustSucceed(client.Receive()).Err.Data).To(ContainSubstring(
				`channel %q: is time, and the writer takes its time from its time_of `+
					`channel, so a write cannot hold "time"`,
				i2.Name,
			))
			Expect(client.CloseSend()).To(Succeed())
			Eventually(done).WithTimeout(5 * time.Second).
				Should(Receive(MatchError(validate.ErrValidation)))
			Expect(stored(ctx, b)).To(BeEmpty())
			Expect(stored(ctx, i2)).To(Equal(telem.NewSeriesSecondsTSV(10, 11).Data))
		},
			Entry("the index alone", false, SpecTimeout(30*time.Second)),
			Entry("the index and data", true, SpecTimeout(30*time.Second)),
		)

		It("Should store a time_of write ahead of the source once the source "+
			"commits its stamps", func(ctx SpecContext) {
			source, sourceDone := open(ctx, apiframer.WriterConfig{
				Keys:  channel.Keys{i2.Key(), c.Key()},
				Start: 5 * telem.SecondTS,
			}, []channel.Channel{c, i2})
			opened(source)
			writeStamps := func(s ...telem.TimeStamp) {
				GinkgoHelper()
				write(
					source,
					channel.Keys{i2.Key(), c.Key()},
					telem.NewSeriesSecondsTSV(s...),
					telem.NewSeries(make([]int64, len(s))),
				)
				commit(source)
			}
			writeStamps(5, 6)
			client, done := open(ctx, apiframer.WriterConfig{
				Keys:   channel.Keys{b.Key()},
				TimeOf: c.Key(),
				Start:  7 * telem.SecondTS,
			}, []channel.Channel{b}, c, i2)
			opened(client)
			write(client, channel.Keys{b.Key()}, telem.NewSeriesV[int64](1, 2, 3))
			commit(client)
			Expect(stored(ctx, b)).To(BeEmpty())
			writeStamps(7, 8, 9)
			commit(client)
			closeWriter(client, done)
			closeWriter(source, sourceDone)
			key := cesium.ChannelKey(b.Key())
			series := MustSucceed(st.TS.Read(ctx, telem.TimeRangeMax, key)).
				Get(key).Series
			Expect(series).To(HaveLen(1))
			Expect(series[0].Data).To(Equal(telem.NewSeriesV[int64](1, 2, 3).Data))
			Expect(series[0].TimeRange).To(Equal(
				(7 * telem.SecondTS).Range(9*telem.SecondTS + 1),
			))
		})

		It("Should stamp an arrival_timed write on arrival", func(ctx SpecContext) {
			client, done := open(ctx, apiframer.WriterConfig{
				Keys:         channel.Keys{a.Key()},
				ArrivalTimed: true,
			}, []channel.Channel{a, i1})
			opened(client)
			write(client, channel.Keys{a.Key()}, telem.NewSeriesV[int64](1, 2))
			commit(client)
			closeWriter(client, done)
			Expect(stored(ctx, i1)).To(HaveLen(2 * 8))
		})
	})
})
