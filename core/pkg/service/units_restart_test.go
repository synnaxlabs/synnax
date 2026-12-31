// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Units over a restart", func() {
	It("Should give a reader the same numbers after a corrected label and a restart",
		func(ctx SpecContext) {
			next := cesium.ChannelKey(distchannel.NewKey(1, 1_000_000))
			store := DeferClose(storagetestutil.OpenLayer(
				GinkgoT().Context(),
				storage.LayerConfig{
					ClockKeys: func(
						_ context.Context, n int,
					) ([]cesium.ChannelKey, error) {
						keys := make([]cesium.ChannelKey, n)
						for i := range keys {
							keys[i] = next
							next++
						}
						return keys, nil
					},
				},
			))
			onStore := distribution.LayerConfig{Storage: store.Layer}
			n := testutil.OpenNode(GinkgoT().Context(), onStore)
			l := MustSucceed(layer.Open(ctx, n))
			ch := channel.Channel{
				Handle:     "pt_1",
				DataType: telem.Float64T,
				Units:    map[channel.UnitKey]string{channel.UnlabeledUnit: "psi"},
			}
			Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return l.Channel.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			write := func(second telem.TimeStamp, unit string) {
				GinkgoHelper()
				w := MustSucceed(l.Framer.OpenWriter(ctx, framer.WriterConfig{
					ControlSubject: control.Subject{Name: "units"},
					Keys:           channel.Keys{ch.Key()},
					Units:          map[channel.Key]string{ch.Key(): unit},
					Start:          second * telem.SecondTS,
				}))
				Expect(w.Write(frame.NewMulti(
					channel.Keys{w.Clocks()[ch.Key()], ch.Key()},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(second),
						telem.NewSeriesV(100.0),
					},
				))).To(BeTrue())
				Expect(w.Close()).To(Succeed())
			}
			read := func(ctx context.Context, s framer.UnitSelection) []float64 {
				GinkgoHelper()
				iter := MustSucceed(l.Framer.OpenIterator(ctx, framer.IteratorConfig{
					Keys:   channel.Keys{ch.Key()},
					Units:  s,
					Bounds: telem.TimeRangeMax,
				}))
				var values []float64
				for ok := iter.SeekFirst(); ok && iter.Next(telem.TimeSpanMax); {
					for _, series := range iter.Value().Get(ch.Key()).Series {
						values = append(values, series.Unmarshal[float64]()...)
					}
				}
				Expect(iter.Close()).To(Succeed())
				return values
			}
			write(1, "")
			write(5, "kPa")
			// The first sample was in kPa all along, and the label said psi.
			Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := l.Channel.NewWriter(tx).Apply(
					ctx,
					ch.Key(),
					channel.NewLabelUnitAction(channel.LabelUnitPayload{
						Key: channel.UnlabeledUnit, Unit: "kPa",
					}),
				)
				return err
			})).To(Succeed())
			fixed := MustSucceed(l.Framer.FixUnits(
				ctx, framer.UnitSelection{}, channel.Keys{ch.Key()},
			))
			Expect(read(ctx, fixed)).To(HaveExactElements(100.0, 100.0))
			Expect(l.Close(ctx)).To(Succeed())
			Expect(n.Close()).To(Succeed())

			n = testutil.NewNode(ctx, onStore)
			l = MustOpenContext(layer.Open(ctx, n))
			Expect(read(ctx, fixed)).To(HaveExactElements(100.0, 100.0))
			psi := framer.UnitSelection{Texts: map[channel.Key]string{ch.Key(): "psi"}}
			Expect(read(ctx, psi)).To(HaveExactElements(
				BeNumerically("~", 14.503773773020923, 1e-9),
				BeNumerically("~", 14.503773773020923, 1e-9),
			))
		},
	)
})
