// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// cspell:words bara barg degc degf Femtoamperes Femtograms Femtokelvins Femtometers
// cspell:words Femtovolts Gibibytes inhg Kibibytes Kiloamperes Kilohms Kilokelvins
// cspell:words Kilopounds klbf kohm kpag mbarg Mebibytes Megaamperes Meganewtons
// cspell:words Microamperes Microcoulombs Microkelvins Micropascals Microstrain
// cspell:words microstrain Microvolts milliamp milliamps Millicoulombs Millikelvins
// cspell:words Millinewtons Millipascals Milliwatts mmhg mohm Mohm Nanoamperes
// cspell:words Nanocoulombs Nanokelvins Nanopascals Nanovolts Picoamperes Picokelvins
// cspell:words Picometers Picopascals Picovolts ustrain µstrain

package unit

import "math"

// Exact sizes that several units build on, in SI units. mercury is the pressure of 1 mm
// of it.
const (
	inch       = 0.0254
	foot       = 12 * inch
	pound      = 0.45359237
	gravity    = 9.80665
	poundForce = pound * gravity
	psi        = poundForce / (inch * inch)
	atmosphere = 101325
	mercury    = 13595.1 * gravity * 1e-3
	gallon     = 231 * inch * inch * inch
	minute     = 60
	hour       = 60 * minute
	// celsiusZero and fahrenheitZero are 0 °C and 0 °F in kelvins.
	celsiusZero    = 273.15
	fahrenheitZero = celsiusZero - 32*5.0/9
)

const (
	pressure      Kind = "pressure"
	gaugePressure Kind = "gauge pressure"
	temperature   Kind = "temperature"
	massFlow      Kind = "mass flow"
	volumeFlow    Kind = "volume flow"
	force         Kind = "force"
	torque        Kind = "torque"
	mass          Kind = "mass"
	length        Kind = "length"
	area          Kind = "area"
	volume        Kind = "volume"
	speed         Kind = "speed"
	acceleration  Kind = "acceleration"
	angle         Kind = "angle"
	rotation      Kind = "rotational speed"
	time          Kind = "time"
	frequency     Kind = "frequency"
	voltage       Kind = "voltage"
	current       Kind = "current"
	resistance    Kind = "resistance"
	charge        Kind = "charge"
	power         Kind = "power"
	energy        Kind = "energy"
	strain        Kind = "strain"
	bridge        Kind = "bridge ratio"
	ratio         Kind = "ratio"
	count         Kind = "count"
	data          Kind = "amount of data"
)

func of(
	kind Kind, symbol, name string, factor float64, aliases ...string,
) Entry {
	return Entry{
		Symbol: symbol, Name: name, Kind: kind, Factor: factor,
		Aliases: aliases,
	}
}

func offset(zero float64, e Entry) Entry {
	e.Offset = zero
	return e
}

func loosely(symbol string, e Entry) Entry {
	e.Loose = append(e.Loose, symbol)
	return e
}

// table holds each unit once, grouped by kind. The base unit of a kind has a factor of
// one. The Arc language names some of these units, and a spec in arc/go keeps their
// factors the same. The table leaves out text that people type for two units: C and F,
// for degrees and for coulombs and farads, and fps, for feet and for frames per second.
var table = []Entry{
	of(pressure, "psi", "Pounds per square inch", psi, "lbf/in²", "lbf/in2"),
	of(pressure, "psia", "Pounds per square inch, absolute", psi),
	of(pressure, "ksi", "Kilopounds per square inch", 1e3*psi),
	of(pressure, "bar", "Bar", 1e5),
	of(pressure, "bara", "Bar, absolute", 1e5),
	of(pressure, "mbar", "Millibar", 1e2),
	of(pressure, "kPa", "Kilopascals", 1e3, "kpa"),
	of(pressure, "MPa", "Megapascals", 1e6),
	of(pressure, "GPa", "Gigapascals", 1e9),
	of(pressure, "Pa", "Pascals", 1, "pascal", "pascals"),
	of(pressure, "mPa", "Millipascals", 1e-3),
	of(pressure, "µPa", "Micropascals", 1e-6, "uPa"),
	of(pressure, "nPa", "Nanopascals", 1e-9),
	of(pressure, "pPa", "Picopascals", 1e-12),
	of(pressure, "atm", "Atmospheres", atmosphere),
	of(pressure, "torr", "Torr", atmosphere/760.0, "Torr"),
	loosely("torr", of(pressure, "mmHg", "Millimeters of mercury", mercury, "mmhg")),
	of(pressure, "inHg", "Inches of mercury", 25.4*mercury, "inhg"),
	of(pressure, "inH₂O", "Inches of water", inch*1e3*gravity, "inH2O", "inh2o"),

	loosely("psi", of(gaugePressure, "psig", "Pounds per square inch, gauge", psi)),
	loosely("bar", of(gaugePressure, "barg", "Bar, gauge", 1e5)),
	loosely("mbar", of(gaugePressure, "mbarg", "Millibar, gauge", 1e2)),
	loosely("kPa", of(gaugePressure, "kPag", "Kilopascals, gauge", 1e3, "kpag")),
	loosely("MPa", of(gaugePressure, "MPag", "Megapascals, gauge", 1e6)),

	offset(celsiusZero, of(
		temperature, "°C", "Degrees Celsius", 1, "degC", "deg C", "degc", "celsius",
	)),
	offset(fahrenheitZero, of(
		temperature, "°F", "Degrees Fahrenheit", 5.0/9,
		"degF", "deg F", "degf", "fahrenheit",
	)),
	of(temperature, "K", "Kelvins", 1, "kelvin", "kelvins"),
	of(temperature, "°R", "Degrees Rankine", 5.0/9, "degR", "deg R", "rankine"),
	of(temperature, "kK", "Kilokelvins", 1e3),
	of(temperature, "mK", "Millikelvins", 1e-3),
	of(temperature, "µK", "Microkelvins", 1e-6, "uK"),
	of(temperature, "nK", "Nanokelvins", 1e-9),
	of(temperature, "pK", "Picokelvins", 1e-12),
	of(temperature, "fK", "Femtokelvins", 1e-15),

	of(massFlow, "kg/s", "Kilograms per second", 1),
	of(massFlow, "g/s", "Grams per second", 1e-3),
	of(massFlow, "lb/s", "Pounds per second", pound, "lbm/s"),
	of(massFlow, "kg/min", "Kilograms per minute", 1.0/minute),
	of(massFlow, "lb/min", "Pounds per minute", pound/minute, "lbm/min"),
	of(massFlow, "kg/h", "Kilograms per hour", 1.0/hour, "kg/hr"),
	of(massFlow, "lb/h", "Pounds per hour", pound/hour, "lb/hr", "lbm/h", "lbm/hr"),

	of(volumeFlow, "gpm", "US gallons per minute", gallon/minute, "gal/min"),
	of(volumeFlow, "L/min", "Liters per minute", 1e-3/minute, "l/min", "lpm"),
	of(volumeFlow, "L/s", "Liters per second", 1e-3, "l/s"),
	of(volumeFlow, "mL/min", "Milliliters per minute", 1e-6/minute, "ml/min"),
	of(volumeFlow, "m³/s", "Cubic meters per second", 1, "m3/s"),
	of(volumeFlow, "m³/h", "Cubic meters per hour", 1.0/hour, "m3/h", "m3/hr"),
	of(
		volumeFlow, "ft³/min", "Cubic feet per minute", foot*foot*foot/minute,
		"ft3/min", "cfm",
	),

	loosely("lb", of(force, "lbf", "Pounds of force", poundForce)),
	of(force, "klbf", "Kilopounds of force", 1e3*poundForce, "kip", "kips"),
	loosely("oz", of(force, "ozf", "Ounces of force", poundForce/16)),
	of(force, "N", "Newtons", 1, "newton", "newtons"),
	of(force, "mN", "Millinewtons", 1e-3),
	of(force, "kN", "Kilonewtons", 1e3),
	of(force, "MN", "Meganewtons", 1e6),
	loosely("kg", of(force, "kgf", "Kilograms of force", gravity)),

	of(torque, "N·m", "Newton meters", 1, "N*m", "N-m", "Nm"),
	of(torque, "kN·m", "Kilonewton meters", 1e3, "kN*m", "kN-m", "kNm"),
	of(
		torque, "ft·lb", "Foot pounds", foot*poundForce,
		"ft*lb", "ft-lb", "ft·lbf", "ft*lbf", "ft-lbf", "lbf·ft", "lbf*ft", "lbf-ft",
	),
	of(
		torque, "in·lb", "Inch pounds", inch*poundForce,
		"in*lb", "in-lb", "in·lbf", "in*lbf", "in-lbf", "lbf·in", "lbf*in", "lbf-in",
	),
	of(torque, "in·oz", "Inch ounces", inch*poundForce/16, "in*oz", "in-oz"),

	of(mass, "kg", "Kilograms", 1, "KG"),
	of(mass, "g", "Grams", 1e-3),
	of(mass, "mg", "Milligrams", 1e-6),
	of(mass, "µg", "Micrograms", 1e-9, "ug"),
	of(mass, "ng", "Nanograms", 1e-12),
	of(mass, "pg", "Picograms", 1e-15),
	of(mass, "fg", "Femtograms", 1e-18),
	of(mass, "t", "Metric tons", 1e3, "ton", "tonne", "tonnes"),
	of(mass, "lb", "Pounds", pound, "LB", "lbs", "lbm"),
	of(mass, "oz", "Ounces", pound/16),

	of(length, "m", "Meters", 1, "meter", "meters"),
	of(length, "km", "Kilometers", 1e3),
	of(length, "dm", "Decimeters", 1e-1),
	of(length, "cm", "Centimeters", 1e-2),
	of(length, "mm", "Millimeters", 1e-3),
	of(length, "µm", "Micrometers", 1e-6, "um", "micron", "microns"),
	of(length, "nm", "Nanometers", 1e-9),
	of(length, "pm", "Picometers", 1e-12),
	of(length, "fm", "Femtometers", 1e-15),
	of(length, "in", "Inches", inch, "IN", "inch", "inches"),
	of(length, "mil", "Thousandths of an inch", 1e-3*inch, "thou"),
	of(length, "ft", "Feet", foot, "FT", "foot", "feet"),
	of(length, "yd", "Yards", 3*foot),
	of(length, "mi", "Miles", 5280*foot, "mile", "miles"),
	of(length, "nmi", "Nautical miles", 1852),

	of(area, "m²", "Square meters", 1, "m2"),
	of(area, "cm²", "Square centimeters", 1e-4, "cm2"),
	of(area, "mm²", "Square millimeters", 1e-6, "mm2"),
	of(area, "in²", "Square inches", inch*inch, "in2"),
	of(area, "ft²", "Square feet", foot*foot, "ft2"),

	of(volume, "L", "Liters", 1e-3, "l", "liter", "liters"),
	of(volume, "mL", "Milliliters", 1e-6, "ml", "cc"),
	of(volume, "m³", "Cubic meters", 1, "m3"),
	of(volume, "cm³", "Cubic centimeters", 1e-6, "cm3"),
	of(volume, "in³", "Cubic inches", inch*inch*inch, "in3"),
	of(volume, "ft³", "Cubic feet", foot*foot*foot, "ft3"),
	of(volume, "gal", "US gallons", gallon, "gallon", "gallons"),

	of(speed, "m/s", "Meters per second", 1),
	of(speed, "mm/s", "Millimeters per second", 1e-3),
	of(speed, "km/h", "Kilometers per hour", 1e3/hour, "kph", "km/hr"),
	of(speed, "ft/s", "Feet per second", foot),
	of(speed, "in/s", "Inches per second", inch, "ips"),
	of(speed, "mph", "Miles per hour", 5280*foot/hour, "mi/h"),
	of(speed, "kn", "Knots", 1852.0/hour, "kt", "knot", "knots"),

	of(acceleration, "m/s²", "Meters per second squared", 1, "m/s2"),
	of(acceleration, "ft/s²", "Feet per second squared", foot, "ft/s2"),
	of(acceleration, "in/s²", "Inches per second squared", inch, "in/s2"),
	loosely("g", of(
		acceleration, "g₀", "Standard gravities", gravity, "g0", "gee", "gees",
	)),

	of(angle, "rad", "Radians", 1, "radian", "radians"),
	of(angle, "°", "Degrees", math.Pi/180, "deg", "degree", "degrees"),
	of(angle, "rev", "Revolutions", 2*math.Pi),

	of(rotation, "rpm", "Revolutions per minute", 2*math.Pi/minute, "rev/min", "r/min"),
	of(rotation, "rps", "Revolutions per second", 2*math.Pi, "rev/s"),
	of(rotation, "rad/s", "Radians per second", 1),
	of(rotation, "°/s", "Degrees per second", math.Pi/180, "deg/s"),

	of(time, "s", "Seconds", 1, "sec", "second", "seconds"),
	of(time, "ms", "Milliseconds", 1e-3, "msec"),
	of(time, "µs", "Microseconds", 1e-6, "us", "usec"),
	of(time, "ns", "Nanoseconds", 1e-9, "nsec"),
	of(time, "min", "Minutes", minute, "minute", "minutes"),
	of(time, "h", "Hours", hour, "hr", "hour", "hours"),
	of(time, "d", "Days", 24*hour, "day", "days"),

	of(frequency, "Hz", "Hertz", 1, "hz", "hertz"),
	of(frequency, "kHz", "Kilohertz", 1e3, "khz"),
	of(frequency, "MHz", "Megahertz", 1e6, "mhz"),
	of(frequency, "GHz", "Gigahertz", 1e9, "ghz"),

	of(voltage, "V", "Volts", 1, "v", "volt", "volts"),
	of(voltage, "mV", "Millivolts", 1e-3, "mv", "millivolt", "millivolts"),
	of(voltage, "µV", "Microvolts", 1e-6, "uV"),
	of(voltage, "nV", "Nanovolts", 1e-9),
	of(voltage, "pV", "Picovolts", 1e-12),
	of(voltage, "fV", "Femtovolts", 1e-15),
	of(voltage, "kV", "Kilovolts", 1e3),
	of(voltage, "MV", "Megavolts", 1e6),

	of(current, "A", "Amperes", 1, "amp", "amps", "ampere", "amperes"),
	of(current, "mA", "Milliamperes", 1e-3, "ma", "milliamp", "milliamps"),
	of(current, "µA", "Microamperes", 1e-6, "uA"),
	of(current, "nA", "Nanoamperes", 1e-9),
	of(current, "pA", "Picoamperes", 1e-12),
	of(current, "fA", "Femtoamperes", 1e-15),
	of(current, "kA", "Kiloamperes", 1e3),
	of(current, "MA", "Megaamperes", 1e6),

	of(resistance, "Ω", "Ohms", 1, "ohm", "ohms"),
	of(resistance, "mΩ", "Milliohms", 1e-3, "mohm"),
	of(resistance, "kΩ", "Kilohms", 1e3, "kohm"),
	of(resistance, "MΩ", "Megohms", 1e6, "Mohm"),

	of(charge, "mC", "Millicoulombs", 1e-3),
	of(charge, "µC", "Microcoulombs", 1e-6, "uC"),
	of(charge, "nC", "Nanocoulombs", 1e-9),
	of(charge, "pC", "Picocoulombs", 1e-12),
	of(charge, "Ah", "Ampere hours", hour),
	of(charge, "mAh", "Milliampere hours", 1e-3*hour),

	of(power, "W", "Watts", 1, "watt", "watts"),
	of(power, "mW", "Milliwatts", 1e-3),
	of(power, "kW", "Kilowatts", 1e3, "kw"),
	of(power, "MW", "Megawatts", 1e6),
	of(power, "hp", "Mechanical horsepower", 550*foot*poundForce),

	of(energy, "J", "Joules", 1, "joule", "joules"),
	of(energy, "kJ", "Kilojoules", 1e3),
	of(energy, "MJ", "Megajoules", 1e6),
	of(energy, "Wh", "Watt hours", hour),
	of(energy, "kWh", "Kilowatt hours", 1e3*hour),

	of(strain, "strain", "Strain", 1),
	of(
		strain, "µε", "Microstrain", 1e-6, "uε", "ue", "microstrain", "ustrain",
		"µstrain",
	),

	of(bridge, "V/V", "Volts per volt", 1),
	of(bridge, "mV/V", "Millivolts per volt", 1e-3),

	of(ratio, "%", "Percent", 1e-2, "pct", "percent"),
	of(ratio, "ppm", "Parts per million", 1e-6),
	of(ratio, "ppb", "Parts per billion", 1e-9),

	of(count, "count", "Counts", 1, "counts"),
	of(count, "samples", "Samples", 1, "sample"),
	of(count, "ticks", "Ticks", 1, "tick"),

	of(data, "bit", "Bits", 1, "bits"),
	of(data, "byte", "Bytes", 8, "bytes"),
	of(data, "KB", "Kilobytes", 8<<10),
	of(data, "MB", "Megabytes", 8<<20),
	of(data, "GB", "Gigabytes", 8<<30),
	of(data, "KiB", "Kibibytes", 8<<10),
	of(data, "MiB", "Mebibytes", 8<<20),
	of(data, "GiB", "Gibibytes", 8<<30),
}
