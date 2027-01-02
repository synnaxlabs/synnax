// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc_test

import (
	"math"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/analyzer/units"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/stl/channels"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Units of a calculation", func() {
	const outKey = 1
	// inputs holds the unit of each input channel. Each channel has the value 50, or
	// the one in values.
	inputs := map[string]string{
		"p_psi": "psi", "t_s": "s", "d_km": "km", "l_m": "m", "a_m2": "m²", "f_n": "N",
		"v_v": "V", "i_a": "A", "w_rpm": "rpm", "q_lpm": "L/min", "tau": "N·m",
		"rho": "kg/m³", "tc": "°C", "n": "widgets", "e_j": "J",
		"bridge": "mV/V", "p_gauge": "psig", "sense": "mV/V/psi", "rate": "g/(kg·s)",
		"t0": "°C", "tk": "K", "tf": "°F",
	}
	values := map[string]float64{"rho": 1000, "t0": 30, "tk": 300}
	// write returns what source writes to the channel out, which has the unit unit.
	write := func(ctx SpecContext, source, unit string) float64 {
		GinkgoHelper()
		defs := map[string]channelDef{
			"out": {dt: units.In(types.F64(), unit), id: outKey},
		}
		digests := make([]channels.Digest, 0, 1+len(inputs))
		digests = append(
			digests,
			channels.Digest{Key: outKey, DataType: telem.Float64T},
		)
		keys := make(map[string]uint32)
		for name, unit := range inputs {
			key := uint32(outKey + 1 + len(keys))
			keys[name] = key
			defs[name] = channelDef{dt: units.In(types.F64(), unit), id: int(key)}
			digests = append(
				digests,
				channels.Digest{Key: key, DataType: telem.Float64T},
			)
		}
		h := newRuntimeHarness(ctx, source, channelSymbols(defs), digests...)
		defer h.Close(ctx)
		for name, key := range keys {
			h.Step(ctx, key, telem.NewSeriesV(lo.ValueOr(values, name, 50)))
		}
		fr, _ := h.Flush()
		written := readAll[float64](fr, outKey)
		Expect(written).ToNot(BeEmpty())
		return written[len(written)-1]
	}

	// The numbers come from Pint 0.26.2.
	DescribeTable(
		"Should write the number that Pint gives",
		func(ctx SpecContext, source, unit string, expected float64) {
			Expect(write(ctx, source+" -> out", unit)).
				To(BeNumerically("~", expected, 1e-14*expected))
		},
		Entry("a speed", "10km / 2h", "m/s", 1.3888888888888888),
		Entry("a force from a pressure", "p_psi * a_m2", "N", 1.7236893232920904e7),
		Entry("an energy from a power", "v_v * i_a * 1h", "J", 9e6),
		Entry("a power from a torque", "tau * w_rpm", "W", 261.79938779914943),
		Entry("a volume from a flow", "q_lpm * t_s", "m³", 0.04166666666666667),
		Entry("the speed of a flow from its pressure",
			"(2 * p_psi / rho) ^ 0.5", "m/s", 26.25786985489943),
		Entry("the speed of a flow with a quotient as the exponent",
			"(2 * p_psi / rho) ^ (1/2)", "m/s", 26.25786985489943),
		Entry("a product as a torque", "2ft * 3lbf", "N·m", 8.134907689988403),
		Entry("a product as an energy", "2ft * 3lbf", "J", 8.134907689988403),
		Entry("a force from two lengths",
			"p_psi * 1in * 1in", "N", 222.41108076302504),
		Entry("a total pressure",
			"p_psi + 0.5 * rho * (50km / 1h) ^ 2", "bar", 4.411884819423687),
		Entry("a speed from a turn", "w_rpm * l_m", "m/s", 261.79938779914943),
		Entry("a sum of two speeds", "50km / 1h + 1m / 1s", "m/s", 14.88888888888889),
		Entry(
			"a pressure from two times",
			"p_psi * 2s / 1ms",
			"bar",
			6894.757293168361,
		),
	)

	DescribeTable("Should write",
		func(ctx SpecContext, source, unit string, expected float64) {
			Expect(write(ctx, source, unit)).
				To(BeNumerically("~", expected, 1e-14*expected))
		},
		Entry("a rate from one over a time", "1 / 2s -> out", "Hz", 0.5),
		Entry("an angle from a voltage per degree",
			"v_v / (100V / 360deg) -> out", "°", 180.0),
		Entry("an angle from a torque per degree",
			"tau / (100Nm / 50deg) -> out", "°", 25.0),
		Entry("the turns of a counter",
			"100count / (200count / 1rev) -> out", "°", 180.0),
		Entry("a percent from a current loop",
			"(i_a - 10000mA) / (80A / 100pct) -> out", "%", 50.0),
		Entry("a percent of a percent", "50pct * 50pct -> out", "%", 25.0),
		Entry("a percent times a ratio",
			"50pct * p_psi / 100psi -> out", "%", 25.0),
		Entry("a percent times a ratio of two units that convert",
			"50pct * v_v / 100000mV -> out", "%", 25.0),
		Entry("an angle times a ratio", "90deg * v_v / 100V -> out", "rev", 0.125),
		Entry("an angle in radians times a ratio",
			"2rad * v_v / 100V -> out", "°", 57.29577951308232),
		Entry("the efficiency of a motor",
			"tau * w_rpm / 523.5987755982989W -> out", "", 0.5),
		Entry("a percent of a pressure", "p_psi * 50pct -> out", "psi", 25.0),
		Entry("the number of a unit that matches", "p_psi * 2s -> out", "psi·s", 100.0),
		Entry("a unit that two units make",
			"p_psi * 2s -> out", "kPa·ms", 50*2*6894.757293168362),
		Entry("a ratio times a number", "p_psi / 10psi * 100 -> out", "", 500.0),
		Entry("a rate of a difference in °C", "(tc - 20degC) / 10s -> out", "K/s", 3.0),
		Entry("the text of a person", "n * t_s -> out", "widgets·s", 2500.0),
		Entry("a sum that a variable holds", `
			func sum(f f64 N) f64 {
				total := f * 2s
				total = total + f * 1000ms
				return f64(total)
			}
			sum(f_n) -> out`, "", 150.0),
		Entry("a result in a composed unit", `
			func speed(d f64 km, t f64 s) f64 km/h { return d / t }
			speed(d_km, t_s) -> out`, "m/s", 1000.0),
		Entry("a sum in a composed unit", `
			func sum(f f64 N) f64 N*s {
				total f64 N * s := f * 2s
				total = total + f * 1000ms
				return total
			}
			sum(f_n) -> out`, "N·s", 150.0),
		Entry("a cast to a composed unit", "f64 kg/m/s^2(p_psi) -> out", "kPa",
			50*6.894757293168362),
		Entry("a series times a channel", `
			func f(i f64 A) f64 mW { return ([1.0V, 3.0V] * i)[1] }
			f(i_a) -> out`, "W", 150.0),
		Entry("a channel times a series in a unit that converts", `
			func f(d f64 m) f64 m2 { return (d * [1.0m, 3.0km])[1] }
			f(l_m) -> out`, "m²", 150000.0),
		Entry("a series divided by a series", `
			func f(d f64 km) f64 mph { return ([d] / [2.0h])[0] }
			f(d_km) -> out`, "km/h", 25.0),
		Entry("the result of a generic function in a product",
			"import math\nmath.abs(v_v) * i_a -> out", "mW", 2.5e6),
		Entry("the result of a generic function for a literal in a product",
			"import math\nmath.abs(-2.5V) * i_a -> out", "W", 125.0),
		Entry("the result of a generic function in a power",
			"import math\nmath.abs(l_m) ^ 2 -> out", "cm²", 2.5e7),
		Entry("the result of a generic function for a literal in a power",
			"import math\nmath.abs(-2.5V) ^ 2 -> out", "V²", 6.25),
		Entry("a whole number with a unit in a generic function",
			"import math\nmath.abs(-2km) -> out", "m", 2000.0),
		Entry("a whole number with a unit in a generic function in a quotient",
			"import math\nmath.abs(-2km) / t_s -> out", "m/s", 40.0),
		Entry("a whole number in the larger unit in a generic function in a product",
			"import math\nv_v * math.abs(-2mV) -> out", "V²", 0.1),
		Entry("a whole number with no unit in a generic function in a product",
			"import math\nmath.abs(-2) * i_a -> out", "A", 100.0),
		Entry("a whole number with a unit in a generic function in a sum",
			"import math\nv_v + math.abs(-2mV) -> out", "mV", 50002.0),
		Entry("a whole number with a unit in two generic functions",
			"import math\nmath.abs(math.abs(-2km)) / t_s -> out", "m/s", 40.0),
		Entry("a quotient of two literals in a generic function",
			"import math\nmath.abs(-2.0km / 4.0s) -> out", "m/s", 500.0),
		Entry("a ratio of two whole numbers in a generic function in a product",
			"import math\nmath.abs(6V / 3V) * i_a -> out", "A", 100.0),
		Entry("a product with a generic result in a generic function",
			"import math\nmath.abs(math.abs(-5) * 2.5km) -> out", "m", 12500.0),
		Entry("a quotient of two generic results in a generic function",
			"import math\nf64(math.abs(math.abs(-3m) / math.abs(12s))) -> out",
			"", 0.25),
		Entry("a variable and a generic result for a literal", `
			import math
			func f(v f64 V) f64 {
				k := 2V
				return f64(k + math.abs(-12V))
			}
			f(v_v) -> out`, "", 14.0),
		Entry("the result of a generic function in a stateful variable", `
			import math
			func f(l f64 cm) f64 m {
				peak $= math.abs(l)
				peak += 1m
				return peak
			}
			f(l_m) -> out`, "m", 51.0),
		// A sum keeps the smaller unit. Here that is the product, which has no kind, so
		// a torque takes the sum. The number is right.
		Entry("a product in a smaller unit and an energy, as a torque",
			"f_n * 1000mm + e_j -> out", "N·m", 100.0),
	)

	DescribeTable("Should keep a ratio that a channel names when other units cancel",
		func(ctx SpecContext, source string) {
			for unit, expected := range map[string]float64{
				"mV/V": 1250, "V/V": 1.25,
			} {
				Expect(write(ctx, source+" -> out", unit)).
					To(BeNumerically("~", expected, 1e-12*expected), unit)
			}
		},
		Entry("a filter", "bridge * t_s / 2000ms"),
		Entry("a filter with its time first", "t_s / 2000ms * bridge"),
		Entry("a correction for the excitation", "bridge * v_v / 2V"),
		Entry("a variable between the two", `
			func f(r f64 mV/V, t f64 s) f64 mV/V { x := r * t return x / 2000ms }
			f(bridge, t_s)`),
	)

	DescribeTable("Should give one number for each order of the factors",
		func(ctx SpecContext, unit string, expected float64, sources ...string) {
			for _, source := range sources {
				for _, out := range []string{"", unit} {
					Expect(write(ctx, source+" -> out", out)).
						To(BeNumerically("~", expected, 1e-12*expected), source+" "+out)
				}
			}
		},
		Entry("a filter", "psi", 1250.0,
			"p_psi * t_s / 2000ms", "t_s * p_psi / 2000ms", "t_s / 2000ms * p_psi",
			"p_psi / 2000ms * t_s"),
		Entry("a filter of a gauge pressure", "psig", 1250.0,
			"p_gauge * t_s / 2000ms", "t_s / 2000ms * p_gauge"),
		Entry("a filter of a percent", "%", 1250.0,
			"50pct * t_s / 2000ms", "t_s / 2000ms * 50pct"),
		Entry("a filter of a unit that a person names", "widgets", 1250.0,
			"n * t_s / 2000ms", "t_s / 2000ms * n"),
		Entry("a filter of a difference in °C", "°C", 760.0,
			"10degC + (tc - 20degC) * t_s / 2000ms",
			"10degC + t_s / 2000ms * (tc - 20degC)"),
		Entry("a reading in °C times a rate and a time", "°C", 50.0,
			"tc * 2hz * 500ms", "2hz * 500ms * tc"),
		Entry("the root of a value", "psi^0.5", 25*math.Sqrt(50),
			"p_psi ^ 0.5 * t_s / 2000ms", "t_s / 2000ms * p_psi ^ 0.5"),
		Entry("a ratio over a pressure, times a pressure", "mV/V", 2500.0,
			"sense * p_psi", "p_psi * sense", "sense * 2psi / 4psi * 100psi", `
			func f(s f64 mV/V/psi, p f64 psi) f64 mV/V { return s * p }
			f(sense, p_psi)`),
		Entry("a pressure from a ratio", "psi", 1.0, "bridge / sense"),
		Entry("a ratio that a rate adds", "g/kg", 2500.0, "rate * t_s", "t_s * rate"),
		Entry("a volume from a flow", "L", 50*50/60.0, "q_lpm * t_s", "t_s * q_lpm"),
		Entry("the flow of a mass", "kg/min", 50.0, "rho * q_lpm", "q_lpm * rho"),
		Entry("a distance from a speed", "km", 50*50/3600.0,
			"d_km / 1h * t_s", "d_km * t_s / 1h", "t_s / 1h * d_km"),
		Entry("a rate times a time", "psi", 100000.0,
			"p_psi * 1khz * 2s", "1khz * p_psi * 2s", "1khz * 2s * p_psi"),
		Entry("whole numbers, which drop the fraction of the result", "L", 2.0, `
			func f(q i64 L/min, t i64 s) f64 L { return f64 L(q * t) }
			f(5lpm, 30s)`),
	)

	DescribeTable("Should give a plain number when units cancel",
		func(ctx SpecContext, source string, expected float64) {
			for _, unit := range []string{"", "%"} {
				Expect(write(ctx, source+" -> out", unit)).
					To(BeNumerically("~", expected, 1e-14*expected), unit)
			}
		},
		Entry("a value over a smaller unit", "v_v * 2.5 / 4mV", 31250.0),
		Entry("a value after one over a smaller unit", "2.5 / 4mV * v_v", 31250.0),
		Entry("a rate times its time", "1hz * 1s", 1.0),
		Entry("a rate times its time in a smaller unit", "1hz * 1000ms", 1.0),
		Entry("a sum with a number", "1khz * t_s + 1", 50001.0),
		Entry("a unit that cancels later", "1khz * v_v * t_s / 2V", 1.25e6),
		Entry("powers", "2khz ^ 2 * (3s) ^ 2", 3.6e7),
		Entry("a power of the number", "(1khz * 2s) ^ 2", 4e6),
		Entry("an exponent", "2.0 ^ (2hz * 1500ms)", 8.0),
		Entry("a turn of a speed", "w_rpm * t_s / 1rev", 50*50/60.0),
		Entry("whole numbers, which drop the fraction of the result", `
			func f(t i64 ms) f64 { return f64(3hz * t) }
			f(500ms)`, 1.0),
		Entry("a series times a number", `
			func f(t f64 s) f64 { return ([1.0khz, 2.0khz] * t)[1] }
			f(t_s)`, 100000.0),
		Entry("a number times a series", `
			func f(t f64 s) f64 { return (t * [1.0khz, 2.0khz])[1] }
			f(t_s)`, 100000.0),
		Entry("a series times a series", `
			func f(t f64 s) f64 { return ([1.0khz] * [t])[0] }
			f(t_s)`, 50000.0),
	)

	DescribeTable("Should convert the result of a compound calculation",
		func(
			ctx SpecContext,
			declaration, target, op, value, result string,
			expected float64,
		) {
			for _, line := range []string{
				target + " " + op + "= " + value,
				target + " = " + target + " " + op + " " + value,
			} {
				source := "func f(p f64 psi) f64 {\n" + declaration + "\n" + line +
					"\nreturn f64(" + result + ")\n}\nf(p_psi) -> out"
				Expect(write(ctx, source, "")).To(Equal(expected), line)
			}
		},
		Entry("a percent of a value", "x := p", "x", "*", "50pct", "x", 25.0),
		Entry("a value over a percent", "x := p", "x", "/", "50pct", "x", 100.0),
		Entry("a percent of an integer", "x := 5psi", "x", "*", "50pct", "x", 2.0),
		Entry("an integer over a percent, with no fraction before it converts",
			"x i64 psi := 149psi", "x", "/", "50pct", "x", 200.0),
		Entry("a percent of a narrow integer",
			"x i8 psi := 2psi", "x", "*", "50pct", "x", 1.0),
		Entry("a percent of a percent", "x := 50pct", "x", "*", "50pct", "x", 25.0),
		Entry("a percent of a stateful variable",
			"x f64 psi $= 50psi", "x", "*", "50pct", "x", 25.0),
		Entry("a percent of a series", "x := [p]", "x", "*", "50.0pct", "x[0]", 25.0),
		Entry("a percent of an element",
			"x := [p]", "x[0]", "*", "50pct", "x[0]", 25.0),
		Entry("a ratio of two units", "x := p", "x", "*", "50cm / 1m", "x", 25.0),
		Entry("a value with no unit", "x := p", "x", "*", "2", "x", 100.0),
		Entry("units that cancel", "x := 4.0hz", "x", "*", "500ms", "x", 2.0),
		Entry("two times that cancel",
			"x := p\ny f64 hz*ms := 500.0", "x", "*", "y", "x", 25.0),
	)

	// The numbers come from Pint 0.26.2. A plot shows the same ones.
	DescribeTable("Should convert one reading of a temperature",
		func(ctx SpecContext, source, unit string, expected float64) {
			Expect(write(ctx, source, unit)).
				To(BeNumerically("~", expected, 1e-9))
		},
		Entry("from °C to K", "tc -> out", "K", 323.15),
		Entry("from °C to °F", "tc -> out", "°F", 122.0),
		Entry("from °C to a small unit", "tc -> out", "mK", 323150.0),
		Entry("from K to °C", "tk -> out", "°C", 26.85),
		Entry("from °F to °C", "tf -> out", "°C", 10.0),
		Entry("from °F to K", "tf -> out", "K", 283.15),
		Entry("in a literal", "300K -> out", "°C", 26.85),
		Entry("in a negative literal", "-10degC -> out", "°F", 14.0),
		Entry("in a cast of a negative literal",
			"f64 degF(-10degC) -> out", "°F", 14.0),
		Entry("in a negative literal argument", `
			func f(t f64 degF) f64 { return f64(t) }
			tc -> f(t=-10degC) -> out`, "", 14.0),
		Entry("in a negative argument of a call", `
			func g(t f64 degF) f64 { return f64(t) }
			func f(t f64 degC) f64 { return g(-10degC) }
			tc -> f(t=tc) -> out`, "", 14.0),
		Entry("in a declaration of a negative literal", `
			func f(t f64 degC) f64 { x f64 degF := -10degC return f64(x) }
			tc -> f(t=tc) -> out`, "", 14.0),
		Entry("in an assignment of a negative literal", `
			func f(t f64 degC) f64 { x := 0degF x = -10degC return f64(x) }
			tc -> f(t=tc) -> out`, "", 14.0),
		Entry("in a result that is a negative literal", `
			func f(t f64 degC) f64 degF { return -10degC }
			tc -> f(t=tc) -> out`, "°F", 14.0),
		Entry("in a negative constant of the program", `
			limit f64 degF := -10degC
			f64(limit) -> out`, "", 14.0),
		Entry("in a cast", "f64 K(tc) -> out", "K", 323.15),
		Entry("in a cast of a cast", "f64 degF(f64 K(tc)) -> out", "°F", 122.0),
		Entry("in a cast of a whole number",
			"f64 K(i32 degC(tc)) -> out", "K", 323.15),
		Entry("in a cast of a literal", "f64 K(50degC) -> out", "K", 323.15),
		Entry("in an average of two casts",
			"(f64 degF(tc) + f64 degF(t0)) / 2 -> out", "°F", 104.0),
		Entry("in a difference of two casts",
			"f64 K(tc) - f64 K(t0) -> out", "K", 20.0),
		Entry("in a product", "f64 K(tc) * 2 -> out", "K", 646.3),
		Entry("in a whole number, with no fraction",
			"f64(i32 K(tc)) -> out", "", 323.0),
		// A conversion through K gives 13.99999999999994, which would be 13.
		Entry("in a whole number that the answer fits", `
			func f(t f64 degC) f64 { return f64(i32 degF(t)) }
			tc -> f(t=-10degC) -> out`, "", 14.0),
		Entry("in a declaration", `
			func f(t f64 degC) f64 { x f64 K := t return f64(x) }
			tc -> f(t=tc) -> out`, "", 323.15),
		Entry("in a literal of a function", `
			func f(t f64 degC) f64 K { return 50degC }
			tc -> f(t=tc) -> out`, "K", 323.15),
		Entry("in a variable that starts as a literal", `
			func f(t f64 degC) f64 { x := 50degC return f64(f64 K(x)) }
			tc -> f(t=tc) -> out`, "", 323.15),
		Entry("in a default", `
			func f(t f64 degC, d f64 degF = -10degC) f64 { return f64(d) }
			tc -> f(t=tc) -> out`, "", 14.0),
		Entry("in an argument that is a constant of the program", `
			limit f64 degC := 50degC
			func f(t f64 degC, d f64 K) f64 { return f64(d) }
			tc -> f(t=tc, d=limit) -> out`, "", 323.15),
		Entry("in an assignment", `
			func f(t f64 degC) f64 { x f64 K := 0.0 x = t return f64(x) }
			tc -> f(t=tc) -> out`, "", 323.15),
		Entry("in an argument of a flow", `
			func f(t f64 K) f64 { return f64(t) }
			tc -> f(t=tc) -> out`, "", 323.15),
		Entry("in an argument of a call", `
			func g(t f64 K) f64 { return f64(t) }
			func f(t f64 degC) f64 { return g(t) }
			tc -> f(t=tc) -> out`, "", 323.15),
		Entry("in a literal argument", `
			func f(t f64 K) f64 { return f64(t) }
			tc -> f(t=50degC) -> out`, "", 323.15),
		Entry("in a result", `
			func f(t f64 degC) f64 K { return t }
			tc -> f(t=tc) -> out`, "K", 323.15),
		Entry("in a write of a function", `
			func f(t f64 degC) { out = t }
			tc -> f(t=tc)`, "K", 323.15),
		Entry("in a constant of the program", `
			limit f64 K := 300.0
			limit -> out`, "°C", 26.85),
		Entry("in a field of a struct", `
			struct tank { lim f64 K }
			ox := tank{lim = 300.0}
			ox.lim -> out`, "°C", 26.85),
		Entry("in a name for a difference", `
			func f(a f64 degC, b f64 degC) f64 K { d f64 degC := a - b return d }
			tc -> f(a=tc, b=30degC) -> out`, "K", 293.15),
		Entry("not in a difference with a name of its own",
			"f64 delta_degC(tc - t0) -> out", "ΔK", 20.0),
	)

	It("Should give a temperature the exact number of a screen", func(ctx SpecContext) {
		c, f := types.ReadUnit("°C"), types.ReadUnit("°F")
		Expect(write(ctx, `
			func f(t f64 degC) f64 { return f64(f64 degF(t)) }
			tc -> f(t=-38.7degC) -> out`, "")).To(Equal(types.ConvertReading(-38.7, c, f)))
	})

	DescribeTable("Should compare readings of two temperatures in the unit of the left",
		func(ctx SpecContext, comparison string, expected float64) {
			Expect(write(ctx, `
				func f(c f64 degC, k f64 K, h f64 degF, i i32 degC, j i32 K) f64 {
					if `+comparison+` { return 1 }
					return 0
				}
				tc -> f(c=tc, k=300K, h=15degF, i=27degC, j=300K) -> out`, "")).To(Equal(expected))
		},
		Entry("°C over K", "c > k", 1.0),
		Entry("K over °C", "k > c", 0.0),
		Entry("°C over a literal in K", "c > 300K", 1.0),
		Entry("°C under a literal in K", "c > 324K", 0.0),
		Entry("°C over a literal in °F", "c > 121degF", 1.0),
		Entry("°C under a literal in °F", "c > 123degF", 0.0),
		Entry("a literal under °C", "80degF < c", 1.0),
		Entry("K over a literal in °C", "k > 26degC", 1.0),
		Entry("K under a literal in °C", "k > 27degC", 0.0),
		Entry("whole numbers, with the fraction that a conversion gives", "i > j", 1.0),
		Entry("whole numbers in the other order", "j < i", 1.0),
		Entry("equal readings", "c == 323.15K", 1.0),
		Entry("over a negative literal", "h > -10degC", 1.0),
		Entry("under a negative literal", "h < -9degC", 1.0),
	)

	DescribeTable("Should compile to the same code as with no units",
		func(ctx SpecContext, source, p, t string) {
			compile := func(p, t string) []byte {
				GinkgoHelper()
				program := MustSucceed(arc.CompileText(
					ctx,
					arc.Text{Raw: source + " -> out"},
					symbol.NewRoot(StaticResolver(channelSymbols(map[string]channelDef{
						"p":   {dt: units.In(types.F64(), p), id: 2},
						"t":   {dt: units.In(types.F64(), t), id: 3},
						"out": {dt: types.F64(), id: outKey},
					})), stl.NewSymbols()),
				))
				return program.WASM
			}
			Expect(compile(p, t)).To(Equal(compile("", "")))
		},
		Entry("a product", "p * t", "psi", "s"),
		Entry("a quotient", "p / t", "km", "s"),
		Entry("a power", "p ^ 2 * t", "psi", "s"),
		Entry("units that cancel to 1", "p * t", "Hz", "s"),
	)
})
