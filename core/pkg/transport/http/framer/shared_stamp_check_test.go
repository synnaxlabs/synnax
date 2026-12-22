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
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apiframer "github.com/synnaxlabs/synnax/pkg/api/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	svcchannel "github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	svcframer "github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/transport/http/framer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe(
	"Check: the rows of a latest or earliest read of indexes that share stamps",
	func() {
		// createClock creates an index and a float channel on it, and writes the values
		// at 10, 20, and 30 s.
		createClock := func(
			ctx SpecContext,
			values ...float64,
		) (svcchannel.Channel, svcchannel.Channel) {
			GinkgoHelper()
			index := svcchannel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.TimestampT,
				IsIndex:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, &index)
			})).To(Succeed())
			data := svcchannel.Channel{
				Name:       UniqueChannelName(),
				DataType:   telem.Float64T,
				LocalIndex: index.LocalKey,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, &data)
			})).To(Succeed())
			keys := svcchannel.Keys{index.Key(), data.Key()}
			w := MustSucceed(framerSvc.OpenWriter(ctx, svcframer.WriterConfig{
				ControlSubject: control.Subject{Name: "shared stamps"},
				Keys:           keys,
				Start:          10 * telem.SecondTS,
			}))
			Expect(w.Write(frame.NewMulti(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(10, 20, 30),
				telem.NewSeriesV(values...),
			}))).To(BeTrue())
			_, authorized := MustSucceed2(w.Commit())
			Expect(authorized).To(BeTrue())
			Expect(w.Close()).To(Succeed())
			return index, data
		}

		DescribeTable(
			"Should count a stamp that two indexes share as one row",
			func(ctx SpecContext, latest, earliest uint32, want []string) {
				firstIndex, first := createClock(ctx, 1, 2, 3)
				secondIndex, second := createClock(ctx, 4, 5, 6)
				res := apiframer.ReadResponse{
					Channels: []svcchannel.Channel{first, second},
					Indexes:  []svcchannel.Channel{firstIndex, secondIndex},
					TimeRanges: []telem.TimeRange{
						{Start: 0, End: 100 * telem.SecondTS},
					},
					Latest:   latest,
					Earliest: earliest,
					OpenIterator: func(
						ctx context.Context,
						keys svcchannel.Keys,
						bounds telem.TimeRange,
						untimed svcchannel.Keys,
						contiguous bool,
					) (*svcframer.Iterator, error) {
						return framerSvc.OpenIterator(ctx, svcframer.IteratorConfig{
							Keys:        keys,
							UntimedKeys: untimed.Unique(),
							Bounds:      bounds,
							Contiguous:  contiguous,
							ChunkSize:   int64(max(latest, earliest)),
						})
					},
					Name: func(_ context.Context, err error) error { return err },
				}
				body := MustSucceed(encode(ctx, framer.NewCSVEncoder(), res))
				lines := strings.Split(strings.TrimSpace(string(body)), "\n")
				stamps := make([]string, 0, len(lines))
				for _, line := range lines[1:] {
					stamps = append(stamps, strings.SplitN(line, ",", 2)[0])
				}
				Expect(stamps).To(Equal(want))
			},
			Entry(
				"latest",
				uint32(2),
				uint32(0),
				[]string{"20000000000", "30000000000"},
			),
			Entry(
				"earliest",
				uint32(0),
				uint32(2),
				[]string{"10000000000", "20000000000"},
			),
		)
	},
)
