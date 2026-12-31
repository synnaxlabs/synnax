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
	"bytes"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	svcchannel "github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	svcframer "github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Stored samples in several units", func() {
	var ch svcchannel.Channel
	// writeIn commits a sample of value in unit to ch at second.
	writeIn := func(ctx SpecContext, second telem.TimeStamp, value float64, unit string) {
		GinkgoHelper()
		w := MustSucceed(framerSvc.OpenWriter(ctx, svcframer.WriterConfig{
			Start:          second * telem.SecondTS,
			Keys:           svcchannel.Keys{ch.Key()},
			ControlSubject: testSubject,
			Units:          map[svcchannel.Key]string{ch.Key(): unit},
		}))
		Expect(w.Write(frame.NewMulti(
			svcchannel.Keys{w.Clocks()[ch.Key()], ch.Key()},
			[]telem.Series{telem.NewSeriesSecondsTSV(second), telem.NewSeriesV(value)},
		))).To(BeTrue())
		Expect(w.Close()).To(Succeed())
	}
	// retrieve returns ch with the units that its writers added.
	retrieve := func(ctx SpecContext) svcchannel.Channel {
		GinkgoHelper()
		var stored svcchannel.Channel
		Expect(channelSvc.NewRetrieve().
			Where(svcchannel.MatchKeys(ch.Key())).
			Entry(&stored).
			Exec(ctx, db)).To(Succeed())
		return stored
	}
	BeforeEach(func(ctx SpecContext) {
		ch = svcchannel.Channel{
			Handle:     UniqueChannelName(),
			DataType: telem.Float64T,
			Units: map[svcchannel.UnitKey]string{
				svcchannel.UnlabeledUnit: "kPa",
			},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		writeIn(ctx, 1, 250, "kPa")
		writeIn(ctx, 2, 3, "MPa")
	})

	It("Should write one column in the unit of the channel", func(ctx SpecContext) {
		Expect(csvRows(MustSucceed(
			encode(ctx, csvEncoder, read(ctx, retrieve(ctx))),
		))).To(Equal([]string{"1000000000,250", "2000000000,3000"}))
	})

	DescribeTable(
		"Should refuse samples that do not convert before the first byte",
		func(ctx SpecContext, encoder http.Encoder) {
			writeIn(ctx, 3, 5, "V")
			var buf bytes.Buffer
			Expect(encoder.EncodeStream(ctx, &buf, read(ctx, retrieve(ctx)))).To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"cannot hold samples of channel "+ch.Handle+" in kPa and in V: "+
						"shorten the time range or remove the channel",
				)),
			))
			Expect(buf.Len()).To(BeZero())
		},
		Entry("CSV", csvEncoder),
		Entry("TDMS", tdmsEncoder),
	)

	It("Should write the newest rows when only older ones do not convert", func(
		ctx SpecContext,
	) {
		writeIn(ctx, 3, 5, "V")
		writeIn(ctx, 4, 4, "MPa")
		res := read(ctx, retrieve(ctx))
		res.Latest = 1
		Expect(csvRows(MustSucceed(encode(ctx, csvEncoder, res)))).
			To(Equal([]string{"4000000000,4000"}))
	})

	It("Should send the unit of each channel before the samples when the read asks "+
		"for it", func(ctx SpecContext) {
		res := read(ctx, retrieve(ctx))
		body := MustSucceed(encode(ctx, frameEncoder, res))
		units := svcframer.UnitSelection{
			Keys: map[svcchannel.Key]uint16{ch.Key(): 0},
		}
		res.Units = &units
		withUnits := MustSucceed(encode(ctx, frameEncoder, res))
		Expect(withUnits[0]).To(BeEquivalentTo(2))
		end := 5 + int(telem.ByteOrder.Uint32(withUnits[1:5]))
		var sent svcframer.UnitSelection
		Expect(json.Codec.Decode(withUnits[5:end], &sent)).To(Succeed())
		Expect(sent.Keys).To(Equal(units.Keys))
		Expect(withUnits[end:]).To(Equal(body))
	})

	It("Should refuse the stored numbers of two units", func(ctx SpecContext) {
		res := response(
			[]svcchannel.Channel{retrieve(ctx)},
			svcframer.IteratorConfig{Units: svcframer.UnitSelection{Stored: true}},
		)
		Expect(encode(ctx, csvEncoder, res)).Error().
			To(MatchError(ContainSubstring("in kPa and in MPa")))
	})
})
