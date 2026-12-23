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
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer/writer"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe(
	"Check: the end of the domain of a clock that a writer of data took",
	func() {
		It("Should end the domain of the clock after the writer writes it, and store "+
			"the samples of the writer before and after the end", func(ctx SpecContext) {
			n, channels, writers := openServices(ctx)
			idx := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.TimestampT,
				IsIndex:  true,
			}
			Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channels.NewWriter(tx).Create(ctx, &idx)
			})).To(Succeed())
			data := channel.Channel{
				Name:       UniqueChannelName(),
				DataType:   telem.Int64T,
				LocalIndex: idx.LocalKey,
			}
			Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channels.NewWriter(tx).Create(ctx, &data)
			})).To(Succeed())
			w := MustSucceed(writers.Open(ctx, writer.Config{
				ControlSubject:   testSubject,
				Keys:             channel.Keys{data.Key()},
				Clocks:           channel.Keys{idx.Key()},
				Start:            10 * telem.SecondTS,
				EnableAutoCommit: new(false),
				Sync:             new(true),
			}))
			stamped := func(seconds []telem.TimeStamp, values ...int64) frame.Frame {
				return frame.NewMulti(
					[]channel.Key{idx.Key(), data.Key()},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(seconds...),
						telem.NewSeriesV(values...),
					},
				)
			}
			Expect(w.Write(stamped([]telem.TimeStamp{10, 11}, 1, 2))).To(BeTrue())
			MustCommit(w)
			Expect(w.EndDomain(channel.Keys{idx.Key()})).To(BeTrue())
			Expect(w.Write(stamped([]telem.TimeStamp{20, 21}, 3, 4))).To(BeTrue())
			MustCommit(w)
			Expect(w.Close()).To(Succeed())
			read := func(key channel.Key, tr telem.TimeRange) []byte {
				GinkgoHelper()
				fr := MustSucceed(n.Storage.TS.Read(ctx, tr, cesium.ChannelKey(key)))
				return DataOf(fr.Get(cesium.ChannelKey(key)))
			}
			Expect(read(idx.Key(), telem.TimeRangeMax)).
				To(Equal(telem.NewSeriesSecondsTSV(10, 11, 20, 21).Data))
			Expect(read(data.Key(), telem.TimeRangeMax)).
				To(Equal(telem.NewSeriesV[int64](1, 2, 3, 4).Data))
			Expect(read(data.Key(), (20 * telem.SecondTS).Range(22*telem.SecondTS))).
				To(Equal(telem.NewSeriesV[int64](3, 4).Data))
		})
	},
)
