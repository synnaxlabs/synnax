// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package write_test

import (
	"math"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	icdv0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/icd/write"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

const xKey, yKey channel.Key = 10, 11

var _ = Describe("Payloads", func() {
	channels := map[channel.Key]icdv0.Channel{
		xKey: {DataType: telem.Float64T},
		yKey: {DataType: telem.Float64T},
	}
	var skips *driver.Skips
	BeforeEach(func() { skips = driver.NewSkips("command", driver.SkipHold) })

	// point returns the Payloads of a message that sends x and y, where y has the
	// variant yField.
	point := func(yField icd.JSONFieldVariant) *write.Payloads {
		GinkgoHelper()
		x, y := jsonField("x", icd.FloatJSONField{}), jsonField("y", yField)
		m := jsonMessage("Point", x, y)
		ic := icd.ICD{Name: "Plant", Messages: []icd.Message{m}}
		return MustSucceed(payloadsOf(
			GinkgoT().Context(),
			icdSvc,
			db,
			writeOf(
				m,
				channelOf(x.Base().Key, xKey, nil),
				channelOf(y.Base().Key, yKey, nil),
			),
			ic,
			channels,
			"target plant/point",
		))
	}

	// both returns a frame of commands to x and y.
	both := func(xs, ys telem.Series) frame.Frame {
		return frame.NewMulti([]channel.Key{xKey, yKey}, []telem.Series{xs, ys})
	}

	// from returns the payloads that d builds from fr, as text.
	from := func(d *write.Payloads, fr frame.Frame) []string {
		var payloads []string
		for _, payload := range d.From(fr, skips) {
			payloads = append(payloads, string(payload))
		}
		return payloads
	}

	It("Should build one payload from the commands of one frame", func() {
		d := point(icd.FloatJSONField{})
		Expect(from(d, both(telem.NewSeriesV(1.0), telem.NewSeriesV(2.0)))).
			To(HaveExactElements(`{"x":1,"y":2}`))
	})

	It(
		"Should send the last command of a channel with fewer commands in a frame",
		func() {
			d := point(icd.FloatJSONField{})
			Expect(from(d, both(telem.NewSeriesV(1.0, 3.0), telem.NewSeriesV(2.0)))).
				To(HaveExactElements(`{"x":1,"y":2}`, `{"x":3,"y":2}`))
		},
	)

	It("Should send the last command of a channel with no new one", func() {
		d := point(icd.FloatJSONField{})
		from(d, both(telem.NewSeriesV(1.0), telem.NewSeriesV(2.0)))
		Expect(from(d, frame.NewUnary(xKey, telem.NewSeriesV(3.0)))).
			To(HaveExactElements(`{"x":3,"y":2}`))
	})

	It("Should send the default of a field with no command yet", func() {
		d := point(icd.FloatJSONField{Default: new(payload.Float(5))})
		Expect(from(d, frame.NewUnary(xKey, telem.NewSeriesV(1.0)))).
			To(HaveExactElements(`{"x":1,"y":5}`))
	})

	It("Should skip each payload that would send a NaN default", func() {
		d := point(icd.FloatJSONField{Default: new(payload.Float(math.NaN()))})
		Expect(from(d, frame.NewUnary(xKey, telem.NewSeriesV(1.0)))).To(BeEmpty())
		w := skips.Warning(time.Now())
		Expect(w).ToNot(BeNil())
		Expect(w.Description).To(Equal("Command for target plant/point: message " +
			"Point: field y: default: NaN is not a JSON number: validation error"))
		Expect(from(d, frame.NewUnary(yKey, telem.NewSeriesV(2.0)))).
			To(HaveExactElements(`{"x":1,"y":2}`))
	})

	It("Should send an empty command instead of the default", func() {
		x, mode := jsonField("x", icd.FloatJSONField{}), jsonField(
			"mode", icd.StringJSONField{Default: new("auto")},
		)
		m := jsonMessage("Mode", x, mode)
		const modeKey channel.Key = 12
		d := MustSucceed(payloadsOf(
			GinkgoT().Context(),
			icdSvc,
			db,
			writeOf(
				m,
				channelOf(x.Base().Key, xKey, nil),
				channelOf(mode.Base().Key, modeKey, nil),
			),
			icd.ICD{Name: "Plant", Messages: []icd.Message{m}},
			map[channel.Key]icdv0.Channel{
				xKey:    {DataType: telem.Float64T},
				modeKey: {DataType: telem.StringT},
			},
			"target plant/mode",
		))
		Expect(from(d, frame.NewMulti(
			[]channel.Key{xKey, modeKey},
			[]telem.Series{telem.NewSeriesV(1.0), telem.NewSeriesV("")},
		))).To(HaveExactElements(`{"x":1,"mode":""}`))
	})

	It("Should build nothing until each field with no default has a command", func() {
		d := point(icd.FloatJSONField{})
		Expect(from(d, frame.NewUnary(xKey, telem.NewSeriesV(1.0)))).To(BeEmpty())
		Expect(skips.Warning(time.Now())).To(BeNil())
		Expect(from(d, frame.NewUnary(yKey, telem.NewSeriesV(2.0)))).
			To(HaveExactElements(`{"x":1,"y":2}`))
	})

	It("Should build a payload once each field that its multiplexor selects has a "+
		"command", func() {
		byteAt := func(name string, offset uint16) icd.BinaryBaseField {
			return icd.BinaryBaseField{
				Key:       uuid.New(),
				Name:      name,
				Scale:     1,
				StartBit:  offset * 8,
				BitLength: 8,
				ByteOrder: icd.ByteOrderLittleEndian,
			}
		}
		mode, a, b := byteAt("mode", 0), byteAt("a", 1), byteAt("b", 2)
		a.Multiplexor, a.MultiplexValues = new(mode.Key), []int32{0}
		b.Multiplexor, b.MultiplexValues = new(mode.Key), []int32{1}
		m := icd.Message{
			Key:  uuid.New(),
			Name: "Muxed",
			Payload: icd.Payload{Variant: icd.BinaryPayload{Fields: []icd.BinaryField{
				{Variant: icd.UnsignedBinaryField{BinaryBaseField: mode}},
				{Variant: icd.UnsignedBinaryField{BinaryBaseField: a}},
				{Variant: icd.UnsignedBinaryField{
					BinaryBaseField: b,
					Default:         new(payload.Unsigned(9)),
				}},
			}}},
		}
		d := MustSucceed(payloadsOf(
			GinkgoT().Context(),
			icdSvc,
			db,
			writeOf(m, channelOf(mode.Key, xKey, nil), channelOf(a.Key, yKey, nil)),
			icd.ICD{Name: "Plant", Messages: []icd.Message{m}},
			channels,
			"target plant/muxed",
		))
		Expect(from(d, frame.NewUnary(xKey, telem.NewSeriesV(0.0)))).To(BeEmpty())
		Expect(from(d, frame.NewUnary(xKey, telem.NewSeriesV(1.0)))).
			To(Equal([]string{"\x01\x00\x09"}))
	})

	It("Should forget every command on a reset", func() {
		d := point(icd.FloatJSONField{})
		from(d, both(telem.NewSeriesV(1.0), telem.NewSeriesV(2.0)))
		d.Reset()
		Expect(from(d, frame.NewUnary(xKey, telem.NewSeriesV(3.0)))).To(BeEmpty())
		Expect(from(d, frame.NewUnary(yKey, telem.NewSeriesV(4.0)))).
			To(HaveExactElements(`{"x":3,"y":4}`))
	})

	It("Should keep the last good command of a field after one it cannot hold", func() {
		d := point(icd.FloatJSONField{})
		from(d, both(telem.NewSeriesV(1.0), telem.NewSeriesV(2.0)))
		Expect(from(d, frame.NewUnary(xKey, telem.NewSeriesV(math.NaN())))).
			To(BeEmpty())
		Expect(from(d, frame.NewUnary(yKey, telem.NewSeriesV(4.0)))).
			To(HaveExactElements(`{"x":1,"y":4}`))
	})

	It("Should drop a command it cannot hold while another field waits", func() {
		d := point(icd.FloatJSONField{})
		Expect(from(d, frame.NewUnary(xKey, telem.NewSeriesV(1.0, math.NaN())))).
			To(BeEmpty())
		Expect(from(d, frame.NewUnary(yKey, telem.NewSeriesV(2.0)))).
			To(HaveExactElements(`{"x":1,"y":2}`))
	})

	It("Should give each payload the row of the commands that it holds", func() {
		d := point(icd.FloatJSONField{})
		var rows []int
		for row := range d.From(both(
			telem.NewSeriesV(math.NaN(), 3.0, 5.0), telem.NewSeriesV(2.0),
		), skips) {
			rows = append(rows, row)
		}
		Expect(rows).To(HaveExactElements(1, 2))
	})

	It("Should send the good commands of a frame that holds a bad one", func() {
		d := point(icd.FloatJSONField{})
		from(d, both(telem.NewSeriesV(1.0), telem.NewSeriesV(2.0)))
		Expect(from(d, both(telem.NewSeriesV(math.NaN()), telem.NewSeriesV(4.0)))).
			To(HaveExactElements(`{"x":1,"y":4}`))
	})

	It("Should build no payload for a frame that holds only bad commands", func() {
		d := point(icd.FloatJSONField{})
		from(d, both(telem.NewSeriesV(1.0), telem.NewSeriesV(2.0)))
		Expect(from(d, frame.NewUnary(xKey, telem.NewSeriesV(math.NaN())))).
			To(BeEmpty())
	})

	It("Should count each command as read and each dropped one as skipped", func() {
		d := point(icd.FloatJSONField{})
		from(d, both(telem.NewSeriesV(math.NaN()), telem.NewSeriesV(4.0)))
		w := skips.Warning(time.Now())
		Expect(w).ToNot(BeNil())
		Expect(w.Message).To(Equal("Skipped 1 of 2 commands"))
		Expect(w.Description).To(HavePrefix("Command for target plant/point: "))
	})

	DescribeTable("Series of another data type than the channel's",
		func(
			dt telem.DataType,
			field icd.JSONFieldVariant,
			commands telem.Series,
			payloads []string,
			skipped string,
		) {
			x := jsonField("x", field)
			m := jsonMessage("Command", x)
			d := MustSucceed(payloadsOf(
				GinkgoT().Context(),
				icdSvc,
				db,
				writeOf(m, channelOf(x.Base().Key, xKey, nil)),
				icd.ICD{Name: "Plant", Messages: []icd.Message{m}},
				map[channel.Key]icdv0.Channel{xKey: {Name: "x_cmd", DataType: dt}},
				"target plant/x",
			))
			Expect(from(d, frame.NewUnary(xKey, commands))).To(ConsistOf(payloads))
			w := skips.Warning(time.Now())
			if skipped == "" {
				Expect(w).To(BeNil())
				return
			}
			Expect(w).ToNot(BeNil())
			Expect(w.Description).To(Equal("Command for target plant/x: " + skipped))
		},
		Entry(
			"Should encode an int32 series on a float64 channel",
			telem.Float64T,
			icd.FloatJSONField{},
			telem.NewSeriesV[int32](3),
			[]string{`{"x":3}`},
			"",
		),
		Entry(
			"Should encode a float64 series on a uint8 channel",
			telem.Uint8T,
			icd.UnsignedJSONField{},
			telem.NewSeriesV(1.0),
			[]string{`{"x":1}`},
			"",
		),
		Entry(
			"Should skip a command that the channel's data type cannot hold and send "+
				"the rest of its series",
			telem.Uint8T,
			icd.UnsignedJSONField{},
			telem.NewSeriesV(300.0, 2.0),
			[]string{`{"x":2}`},
			"channel x_cmd: value 300 of a float64 series is out of range of uint8",
		),
		Entry(
			"Should skip a float with a fraction on an integer channel and send the "+
				"rest of its series",
			telem.Int32T,
			icd.IntegerJSONField{},
			telem.NewSeriesV(2.7, 2.0),
			[]string{`{"x":2}`},
			"channel x_cmd: value 2.7 of a float64 series is not a whole number, so "+
				"int32 cannot hold it",
		),
		Entry(
			"Should skip a NaN on an integer channel as out of range",
			telem.Int32T,
			icd.IntegerJSONField{},
			telem.NewSeriesV(math.NaN(), 2.0),
			[]string{`{"x":2}`},
			"channel x_cmd: value NaN of a float64 series is out of range of int32",
		),
		Entry(
			"Should skip an integer with more significant bits than a float64 holds "+
				"and send the rest of its series",
			telem.Float64T,
			icd.FloatJSONField{},
			telem.NewSeriesV[int64](9007199254740993, 2),
			[]string{`{"x":2}`},
			"channel x_cmd: value 9007199254740993 of an int64 series has too many "+
				"significant bits, so float64 cannot hold it",
		),
		Entry(
			"Should skip an integer with more significant bits than a float32 holds "+
				"and send the rest of its series",
			telem.Float32T,
			icd.FloatJSONField{},
			telem.NewSeriesV[uint32](16777217, 2),
			[]string{`{"x":2}`},
			"channel x_cmd: value 16777217 of a uint32 series has too many "+
				"significant bits, so float32 cannot hold it",
		),
		Entry(
			"Should encode each large integer that a float32 holds exactly",
			telem.Float32T,
			icd.FloatJSONField{},
			telem.NewSeriesV[int64](-33554432, 16777215),
			[]string{`{"x":-33554432}`, `{"x":16777215}`},
			"",
		),
		Entry(
			"Should round a float64 to the nearest float32",
			telem.Float32T,
			icd.FloatJSONField{},
			telem.NewSeriesV(0.1),
			[]string{`{"x":0.10000000149011612}`},
			"",
		),
		Entry(
			"Should skip a float64 past the range of a float32 and send the rest of "+
				"its series",
			telem.Float32T,
			icd.FloatJSONField{},
			telem.NewSeriesV(1e39, 2.0),
			[]string{`{"x":2}`},
			"channel x_cmd: value 1e+39 of a float64 series is out of range of float32",
		),
		Entry(
			"Should skip a float other than 0 or 1 on a boolean channel and send the "+
				"rest of its series",
			telem.BooleanT,
			icd.BooleanJSONField{},
			telem.NewSeriesV(0.5, 1.0),
			[]string{`{"x":true}`},
			"channel x_cmd: value 0.5 of a float64 series is not 0 or 1, so boolean "+
				"cannot hold it",
		),
		Entry(
			"Should skip a NaN on a boolean channel",
			telem.BooleanT,
			icd.BooleanJSONField{},
			telem.NewSeriesV(math.NaN(), 0.0),
			[]string{`{"x":false}`},
			"channel x_cmd: value NaN of a float64 series is not 0 or 1, so boolean "+
				"cannot hold it",
		),
		Entry(
			"Should skip an integer other than 0 or 1 on a boolean channel",
			telem.BooleanT,
			icd.BooleanJSONField{},
			telem.NewSeriesV[int32](2, 0),
			[]string{`{"x":false}`},
			"channel x_cmd: value 2 of an int32 series is not 0 or 1, so boolean "+
				"cannot hold it",
		),
		Entry(
			"Should skip an unsigned integer other than 0 or 1 on a boolean channel",
			telem.BooleanT,
			icd.BooleanJSONField{},
			telem.NewSeriesV[uint8](2, 1),
			[]string{`{"x":true}`},
			"channel x_cmd: value 2 of a uint8 series is not 0 or 1, so boolean "+
				"cannot hold it",
		),
		Entry(
			"Should skip each command of a series that does not convert",
			telem.Uint8T,
			icd.UnsignedJSONField{},
			telem.NewSeriesV("open"),
			[]string{},
			"channel x_cmd: cannot convert a string series to uint8",
		),
		Entry(
			"Should encode a series of the channel's own data type",
			telem.Uint8T,
			icd.UnsignedJSONField{},
			telem.NewSeriesV[uint8](5),
			[]string{`{"x":5}`},
			"",
		),
	)

	It("Should return the command channel of each channel binding in order", func() {
		Expect(point(icd.FloatJSONField{}).Channels()).
			To(Equal(channel.Keys{xKey, yKey}))
	})

	It("Should return a validation error for a command channel that does not exist",
		func() {
			x := jsonField("x", icd.FloatJSONField{})
			m := jsonMessage("Point", x)
			ic := icd.ICD{Name: "Plant", Messages: []icd.Message{m}}
			Expect(payloadsOf(
				GinkgoT().Context(),
				icdSvc,
				db,
				writeOf(
					m,
					channelOf(x.Base().Key, 99, nil),
				),
				ic,
				channels,
				"target",
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("channel 99 does not exist")),
			))
		},
	)
})

var _ = Describe("ChannelBindings", func() {
	It("Should return the channel bindings of a message in binding order", func() {
		Expect(write.ChannelBindings(writeOf(
			setpoint,
			channelOf(temp.Base().Key, xKey, nil),
			fixed(mode, icd.StringWriteValue{Value: "manual"}),
			channelOf(limit.Base().Key, yKey, nil),
		))).To(HaveExactElements(
			SatisfyAll(HaveField("Field", temp.Base().Key), HaveField("Channel", xKey)),
			SatisfyAll(
				HaveField("Field", limit.Base().Key),
				HaveField("Channel", yKey),
			),
		))
	})

	It("Should return no bindings for a message that binds only values", func() {
		Expect(write.ChannelBindings(
			writeOf(setpoint, fixed(mode, icd.StringWriteValue{Value: "manual"})),
		)).To(BeEmpty())
	})
})
