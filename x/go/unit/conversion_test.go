// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// cspell:words bara barg

package unit_test

import (
	"math"
	"slices"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/unit"
)

func conversion(from, to string) unit.Conversion {
	GinkgoHelper()
	return MustBeOK(unit.NewConversion(find(from), find(to)))
}

// convert returns value, which is in the unit from, in the unit to.
func convert(value float64, from, to string) float64 {
	GinkgoHelper()
	s := conversion(from, to).Series(telem.NewSeriesV(value))
	return s.Unmarshal[float64]()[0]
}

func convertEntries() []TableEntry {
	GinkgoHelper()
	type convertCase struct {
		Name     string  `json:"name"`
		Value    float64 `json:"value"`
		From     string  `json:"from"`
		To       string  `json:"to"`
		Expected float64 `json:"expected"`
	}
	return lo.Map(
		readCases[convertCase]("convert.json"),
		func(c convertCase, _ int) TableEntry {
			return Entry(c.Name, c.Value, c.From, c.To, c.Expected)
		},
	)
}

var _ = Describe("Conversion", func() {
	// These have a round answer that a person expects to see with no stray digits.
	DescribeTable("Should give the exact answer",
		func(value float64, from, to string, expected float64) {
			Expect(convert(value, from, to)).To(Equal(expected))
		},
		convertEntries(),
	)

	DescribeTable("Should turn a value into another unit of its kind",
		func(value float64, from, to string, expected float64) {
			Expect(convert(value, from, to)).
				To(BeNumerically("~", expected, 1e-9*max(1, expected)))
		},
		Entry("psi to bar", 100.0, "psi", "bar", 6.894757293168361),
		Entry("bar to psi", 50.0, "bar", "psi", 725.1886886510489),
		Entry("absolute zero in °F", 0.0, "K", "°F", -459.67),
		Entry("absolute zero in °R", 0.0, "K", "°R", 0.0),
		Entry("gallons to liters", 1.0, "gal", "L", 3.785411784),
		Entry("pounds of force to newtons", 1.0, "lbf", "N", 4.4482216152605),
		Entry("rpm to degrees per second", 1.0, "rpm", "°/s", 6.0),
		Entry("horsepower to watts", 1.0, "hp", "W", 745.6998715822702),
		Entry("miles per hour to km/h", 60.0, "mph", "km/h", 96.56064),
	)

	DescribeTable("Should keep apart quantities that do not convert",
		func(a, b string) {
			_, ok := unit.NewConversion(find(a), find(b))
			Expect(ok).To(BeFalse())
			_, ok = unit.NewConversion(find(b), find(a))
			Expect(ok).To(BeFalse())
		},
		Entry("pressure and gauge pressure", "psi", "psig"),
		Entry("pressure and absolute pressure", "psi", "psia"),
		Entry("absolute and gauge pressure", "bara", "barg"),
		Entry("mass and force", "lb", "lbf"),
		Entry("a temperature and a difference of temperature", "°C", "Δ°C"),
		Entry("torque and energy", "N·m", "J"),
		Entry("a ratio of voltages and a voltage", "mV/V", "mV"),
		Entry("frequency and rotational speed", "Hz", "rpm"),
	)

	DescribeTable("Converts",
		func(from, to string, want bool) {
			Expect(unit.Converts(from, to)).To(Equal(want))
			Expect(unit.Converts(to, from)).To(Equal(want))
		},
		Entry("two units of one quantity", "psi", "bar", true),
		Entry("two spellings of one unit", "um", " µm ", true),
		Entry("units of two quantities", "psi", "V", false),
		Entry("units that differ in their zero", "psi", "psig", false),
		Entry("one text that names no unit", "widgets", " widgets", true),
		Entry("two texts that name no unit", "widgets", "gadgets", false),
		Entry("a unit and a text that names none", "psi", "widgets", false),
		Entry("no text", "", "", true),
		Entry("a unit and no text", "psi", "", false),
	)

	DescribeTable("Between",
		func(from, to string) {
			Expect(MustBeOK(unit.Between(from, to))).
				To(Equal(MustBeOK(unit.NewConversion(find(from), find(to)))))
		},
		Entry("two units of one quantity", "psi", "bar"),
		Entry("two spellings of one unit", "um", " µm "),
	)

	DescribeTable("Between that returns false",
		func(from, to string) {
			_, ok := unit.Between(from, to)
			Expect(ok).To(BeFalse())
			_, ok = unit.Between(to, from)
			Expect(ok).To(BeFalse())
		},
		Entry("for units of two quantities", "psi", "V"),
		Entry("for a text that names no unit", "psi", "widgets"),
		Entry("for no text", "psi", ""),
	)

	It("Should be the identity only between two units of one size", func() {
		for _, u := range unit.Units() {
			Expect(MustBeOK(unit.Between(u.Symbol, u.Symbol)).Identity()).
				To(BeTrue(), u.Symbol)
		}
		Expect(MustBeOK(unit.Between("hPa", "mbar")).Identity()).To(BeTrue())
		Expect(MustBeOK(unit.Between("psi", "bar")).Identity()).To(BeFalse())
		Expect(MustBeOK(unit.Between("degC", "K")).Identity()).To(BeFalse())
	})

	It("Should change no value between two units of one size", func() {
		value := 0.1 + 0.2
		for _, u := range unit.Units() {
			Expect(convert(value, u.Symbol, u.Symbol)).To(Equal(value), u.Symbol)
		}
		Expect(convert(value, "hPa", "mbar")).To(Equal(value))
	})

	DescribeTable("Measures",
		func(dt telem.DataType, expected bool) {
			Expect(unit.Measures(dt)).To(Equal(expected))
		},
		Entry("float32", telem.Float32T, true),
		Entry("float64", telem.Float64T, true),
		Entry("int8", telem.Int8T, true),
		Entry("int16", telem.Int16T, true),
		Entry("int32", telem.Int32T, true),
		Entry("int64", telem.Int64T, true),
		Entry("uint8", telem.Uint8T, true),
		Entry("uint16", telem.Uint16T, true),
		Entry("uint32", telem.Uint32T, true),
		Entry("uint64", telem.Uint64T, true),
		Entry("boolean", telem.BooleanT, false),
		Entry("timestamp", telem.TimestampT, false),
		Entry("string", telem.StringT, false),
		Entry("no type", telem.DataType(""), false),
	)

	Describe("Series", func() {
		DescribeTable(
			"Should keep the fractions of each number type",
			func(in, expected telem.Series) {
				Expect(conversion("mV", "V").Series(in)).To(Equal(expected))
			},
			Entry("float64", telem.NewSeriesV(1500.0, 5), telem.NewSeriesV(1.5, 0.005)),
			Entry(
				"float32",
				telem.NewSeriesV[float32](
					1500,
					5,
				),
				telem.NewSeriesV[float32](1.5, 0.005),
			),
			Entry(
				"int8",
				telem.NewSeriesV[int8](15, -5),
				telem.NewSeriesV(0.015, -0.005),
			),
			Entry("int16",
				telem.NewSeriesV[int16](1500, -5), telem.NewSeriesV(1.5, -0.005),
			),
			Entry("int32",
				telem.NewSeriesV[int32](1500, -5), telem.NewSeriesV(1.5, -0.005),
			),
			Entry("int64",
				telem.NewSeriesV[int64](1500, -5), telem.NewSeriesV(1.5, -0.005),
			),
			Entry(
				"uint8",
				telem.NewSeriesV[uint8](15, 5),
				telem.NewSeriesV(0.015, 0.005),
			),
			Entry(
				"uint16",
				telem.NewSeriesV[uint16](1500, 5),
				telem.NewSeriesV(1.5, 0.005),
			),
			Entry(
				"uint32",
				telem.NewSeriesV[uint32](1500, 5),
				telem.NewSeriesV(1.5, 0.005),
			),
			Entry(
				"uint64",
				telem.NewSeriesV[uint64](1500, 5),
				telem.NewSeriesV(1.5, 0.005),
			),
			Entry("no samples", telem.NewSeriesV[int16](), telem.NewSeriesV[float64]()),
		)

		DescribeTable("Should leave a type that measures nothing as it is",
			func(in telem.Series) {
				Expect(conversion("mV", "V").Series(in)).To(Equal(in))
			},
			Entry("a boolean", telem.NewSeriesV(true, false)),
			Entry("a timestamp", telem.NewSeriesV(telem.SecondTS, 2*telem.SecondTS)),
			Entry("text", telem.NewSeriesV("1500", "5")),
		)

		// A float32 is only near the number that a person typed.
		DescribeTable("Should give a float32 the whole number that it stands for",
			func(in float32, from, to string, want float32) {
				Expect(conversion(from, to).Series(telem.NewSeriesV(in))).
					To(Equal(telem.NewSeriesV(want)))
			},
			Entry("below it", float32(4.2), "bar", "kPa", float32(420)),
			Entry("above it", float32(4.3), "bar", "kPa", float32(430)),
			Entry("with an offset", float32(33.8), "°F", "°C", float32(1)),
			Entry("half a step of the sample from it",
				float32(1.9999999), "bar", "kPa", float32(200)),
			Entry("but keep a fraction that is further from it",
				float32(118.149979), "K", "°F", float32(-247.000046)),
		)

		It("Should convert every sample of a long series", func() {
			in, want := make([]float32, 300), make([]float32, 300)
			for i := range in {
				in[i], want[i] = float32(i), float32(1000*i)
			}
			Expect(conversion("kV", "V").Series(telem.NewSeries(in))).
				To(Equal(telem.NewSeries(want)))
		})

		It("Should convert the zero of a temperature", func() {
			Expect(
				conversion("°C", "°F").Series(telem.NewSeriesV[float32](0, 100, -40)),
			).
				To(Equal(telem.NewSeriesV[float32](32, 212, -40)))
		})

		It("Should keep a value that is not a number, and one with no bound", func() {
			out := conversion("psi", "bar").
				Series(telem.NewSeriesV(math.NaN(), math.Inf(1), math.Inf(-1)))
			Expect(out.Unmarshal[float64]()).To(HaveExactElements(
				Satisfy(math.IsNaN), Equal(math.Inf(1)), Equal(math.Inf(-1)),
			))
		})

		It("Should keep the other fields and the buffer of the series", func() {
			in := telem.NewSeriesV(1500.0)
			in.Alignment, in.AlignmentMultiple = telem.NewAlignment(2, 5), 4
			in.TimeRange = telem.SecondTS.SpanRange(telem.Second)
			in.Clock, in.Unit = 7, 3
			expected, data := in, slices.Clone(in.Data)
			expected.Data = telem.NewSeriesV(1.5).Data
			Expect(conversion("mV", "V").Series(in)).To(Equal(expected))
			Expect(in.Data).To(Equal(data))
		})
	})
})

func BenchmarkConversionSeries(b *testing.B) {
	c, _ := unit.NewConversion(
		unit.Unit{Kind: unit.KindPressure, Factor: 8896443230521, Divisor: 1290320000},
		unit.Unit{Kind: unit.KindPressure, Factor: 100000, Divisor: 1},
	)
	for _, bench := range []struct {
		name   string
		series telem.Series
	}{
		{"float32", telem.NewSeries(make([]float32, 1000))},
		{"float64", telem.NewSeries(make([]float64, 1000))},
		{"int16", telem.NewSeries(make([]int16, 1000))},
	} {
		b.Run(bench.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				c.Series(bench.series)
			}
		})
	}
}
