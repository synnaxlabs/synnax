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
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("One Cesium claim per key", func() {
	DescribeTable(
		"Should stream an index and its data with one alignment from a writer of the "+
			"clock while a session of the data channel alone holds it",
		func(ctx SpecContext, pointerLog bool) {
			r := newTestRelay(10)
			db := mustOpenRelayDB(ctx, pointerLog, r)
			idx, data := GenerateChannelKey(), GenerateChannelKey()
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
			)).To(Succeed())
			open := func(
				name string,
				auth control.Authority,
				keys channel.Keys,
			) *writer.Writer {
				GinkgoHelper()
				return DeferClose(MustSucceed(db.svc.Open(ctx, writer.Config{
					ControlSubject:   control.Subject{Key: name, Name: name},
					Keys:             keys,
					Start:            10 * telem.SecondTS,
					Authorities:      []control.Authority{auth},
					EnableAutoCommit: new(false),
					Sync:             new(true),
				})))
			}
			dataKeys := channel.Keys{channel.Key(data)}
			keys := channel.Keys{channel.Key(idx), channel.Key(data)}
			open("values", 1, dataKeys)
			both := open("both", 2, keys)
			Expect(both.Write(frame.NewMulti(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(10, 11, 12),
				telem.NewSeriesV[int64](1, 2, 3),
			}))).To(BeTrue())
			var res relay.Response
			Eventually(r.Outlet()).Should(Receive(&res))
			Expect(res.Frame.Get(channel.Key(idx)).Series[0].Alignment).
				To(Equal(res.Frame.Get(channel.Key(data)).Series[0].Alignment))
			end, authorized := MustSucceed2(both.Commit())
			Expect(authorized).To(BeTrue())
			Expect(end).To(Equal(12*telem.SecondTS + 1))
			fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
			Expect(fr.Get(data).Series).
				To(ConsistOf(MatchSeriesDataV[int64](1, 2, 3)))
		},
		Entry("on the old layout", false),
		Entry("on the pointer log", true),
	)
	DescribeTable(
		"Should store the data of a session that takes control of a data channel "+
			"from a writer of its clock",
		func(ctx SpecContext, pointerLog bool, stored types.GomegaMatcher) {
			db := mustOpenRelayDB(ctx, pointerLog, newTestRelay(100))
			idx, data := GenerateChannelKey(), GenerateChannelKey()
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
			)).To(Succeed())
			keys := channel.Keys{channel.Key(idx), channel.Key(data)}
			dataKeys := channel.Keys{channel.Key(data)}
			open := func(
				name string,
				auth control.Authority,
				start telem.TimeStamp,
				keys channel.Keys,
			) *writer.Writer {
				GinkgoHelper()
				auths := make([]control.Authority, len(keys))
				for i := range auths {
					auths[i] = auth
				}
				return DeferClose(MustSucceed(db.svc.Open(ctx, writer.Config{
					ControlSubject:   control.Subject{Key: name, Name: name},
					Keys:             keys,
					Start:            start,
					Authorities:      auths,
					EnableAutoCommit: new(false),
					Sync:             new(true),
				})))
			}
			both := open("both", 1, 10*telem.SecondTS, keys)
			Expect(both.Write(frame.NewMulti(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(10, 11, 12),
				telem.NewSeriesV[int64](1, 2, 3),
			}))).To(BeTrue())
			Expect(MustCommit(both)).To(Equal(12*telem.SecondTS + 1))
			// values starts after the stored data, so its claim is free.
			values := open("values", 2, 13*telem.SecondTS, dataKeys)
			Expect(both.Write(frame.NewMulti(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(13, 14, 15),
				telem.NewSeriesV[int64](4, 5, 6),
			}))).To(BeFalse())
			_, authorized := MustSucceed2(both.Commit())
			Expect(authorized).To(BeFalse())
			Expect(values.Write(frame.NewMulti(dataKeys, []telem.Series{
				telem.NewSeriesV[int64](7, 8, 9),
			}))).To(BeTrue())
			end, authorized := MustSucceed2(values.Commit())
			Expect(authorized).To(BeTrue())
			Expect(end).To(Equal(15*telem.SecondTS + 1))
			fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
			Expect(fr.Get(data).Series).To(stored)
		},
		Entry("on the old layout", false, ConsistOf(
			MatchSeriesDataV[int64](1, 2, 3),
			MatchSeriesDataV[int64](7, 8, 9),
		)),
		Entry(
			"on the pointer log, in one series",
			true,
			ConsistOf(MatchSeriesDataV[int64](1, 2, 3, 7, 8, 9)),
		),
	)

	It("Should make the stamps of a session durable at its sync after a writer of "+
		"higher authority took its clock", func(ctx SpecContext) {
		fsys := MustSucceed(fault.New(fault.Config{}))
		db := openTestDB(ctx, fsys, true, alamos.Instrumentation{})
		idx := GenerateChannelKey()
		vData, aData := GenerateChannelKey(), GenerateChannelKey()
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: vData, Index: idx, DataType: telem.Int64T},
			cesium.Channel{Key: aData, Index: idx, DataType: telem.Int64T},
		)).To(Succeed())
		open := func(
			name string,
			auth control.Authority,
			keys channel.Keys,
			sync bool,
		) *writer.Writer {
			GinkgoHelper()
			return DeferClose(MustSucceed(db.svc.Open(ctx, writer.Config{
				ControlSubject:   control.Subject{Key: name, Name: name},
				Keys:             keys,
				Start:            10 * telem.SecondTS,
				Authorities:      []control.Authority{auth},
				EnableAutoCommit: new(false),
				Sync:             new(sync),
			})))
		}
		vKeys := channel.Keys{channel.Key(idx), channel.Key(vData)}
		aKeys := channel.Keys{channel.Key(idx), channel.Key(aData)}
		v := open("v", 1, vKeys, true)
		Expect(v.Write(frame.NewMulti(vKeys, []telem.Series{
			telem.NewSeriesSecondsTSV(10, 11, 12),
			telem.NewSeriesV[int64](1, 2, 3),
		}))).To(BeTrue())
		a := open("a", 2, aKeys, false)
		Expect(a.Write(frame.NewMulti(aKeys, []telem.Series{
			telem.NewSeriesSecondsTSV(13, 14, 15),
			telem.NewSeriesV[int64](4, 5, 6),
		}))).To(BeTrue())
		Expect(MustCommit(a)).To(Equal(15*telem.SecondTS + 1))
		end, authorized := MustSucceed2(v.Commit())
		Expect(authorized).To(BeTrue())
		Expect(end).To(Equal(12*telem.SecondTS + 1))
		image := MustSucceed(fsys.Crash(fault.CrashConfig{}))
		reopened := mustOpenLogDBOnFS(ctx, image)
		fr := MustSucceed(reopened.Read(ctx, telem.TimeRangeMax, vData))
		Expect(fr.Get(vData).Series).To(ConsistOf(MatchSeriesDataV[int64](1, 2, 3)))
	})
})
