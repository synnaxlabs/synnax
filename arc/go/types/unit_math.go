// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package types

import (
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/unit"
	"github.com/synnaxlabs/x/validate"
)

// dimTorque has an angle that only tells a torque from an energy and from a product of
// a force and a length.
var dimTorque = Dimensions{Mass: 1, Length: 2, Time: -2, Angle: -1}

// kindDimensions holds the dimensions of each kind of unit in the shared list.
var kindDimensions = map[unit.Kind]Dimensions{
	unit.KindPressure:              dimPressure,
	unit.KindAbsolutePressure:      dimPressure,
	unit.KindGaugePressure:         dimPressure,
	unit.KindTemperature:           DimTemperature,
	unit.KindTemperatureDifference: DimTemperature,
	unit.KindMassFlow:              {Mass: 1, Time: -1},
	unit.KindVolumeFlow:            {Length: 3, Time: -1},
	unit.KindForce:                 {Mass: 1, Length: 1, Time: -2},
	unit.KindTorque:                dimTorque,
	unit.KindMass:                  {Mass: 1},
	unit.KindLength:                {Length: 1},
	unit.KindArea:                  {Length: 2},
	unit.KindVolume:                {Length: 3},
	unit.KindSpeed:                 {Length: 1, Time: -1},
	unit.KindAcceleration:          {Length: 1, Time: -2},
	unit.KindAngle:                 dimAngle,
	unit.KindRotationalSpeed:       {Angle: 1, Time: -1},
	unit.KindTime:                  DimTime,
	unit.KindFrequency:             dimFrequency,
	unit.KindVoltage:               {Mass: 1, Length: 2, Time: -3, Current: -1},
	unit.KindCurrent:               {Current: 1},
	unit.KindResistance:            {Mass: 1, Length: 2, Time: -3, Current: -2},
	unit.KindCharge:                {Current: 1, Time: 1},
	unit.KindPower:                 {Mass: 1, Length: 2, Time: -3},
	unit.KindEnergy:                {Mass: 1, Length: 2, Time: -2},
	unit.KindStrain:                dimNone,
	unit.KindBridgeRatio:           dimNone,
	unit.KindRatio:                 dimNone,
	unit.KindCount:                 {Count: 1},
	unit.KindAmountOfData:          {Data: 1},
}

// own holds the units that the rest of Synnax refuses, because their names also mean
// another size: ton is 1,000 kg and not 2,000 lb, and the others count 1,024 bytes and
// not 1,000.
var own = map[string]unit.Unit{
	"ton": {Symbol: "ton", Kind: unit.KindMass, Factor: 1000, Divisor: 1},
	"KB":  {Symbol: "KB", Kind: unit.KindAmountOfData, Factor: 8 << 10, Divisor: 1},
	"MB":  {Symbol: "MB", Kind: unit.KindAmountOfData, Factor: 8 << 20, Divisor: 1},
	"GB":  {Symbol: "GB", Kind: unit.KindAmountOfData, Factor: 8 << 30, Divisor: 1},
}

// listed is the shared list. unit.Units makes a new one at each call.
var listed = unit.Units()

// relative holds the kinds that count from a zero of their own, which math never gives.
var relative = set.New(
	unit.KindAbsolutePressure, unit.KindGaugePressure, unit.KindTemperatureDifference,
)

var comparisons = set.New("==", "!=", "<", "<=", ">", ">=")

const (
	// absoluteZero is how far below 0 °C each absolute scale of temperature starts.
	absoluteZero = 273.15
	// sizeTolerance is the relative error that the product of a few sizes can have.
	sizeTolerance = 1e-12
)

// NamedUnit returns the unit that a type or a literal names, such as psi or kg/m^3. A
// listed unit keeps its name as written, except one with no scale, because that one
// equals only the unit with its name.
func NamedUnit(name string) (*Unit, bool) {
	if shared, ok := find(name, true); ok {
		u := fromShared(shared)
		if u.Scale != 0 {
			u.Name = name
		}
		return u, true
	}
	factors := written(name, true)
	u := newUnit(factors)
	if u == nil || u.Scale == 0 {
		return nil, false
	}
	u.Name = nameOf(factors)
	return u, true
}

// typeUnit matches the units that the grammar allows after a type.
var typeUnit = regexp.MustCompile(`^[A-Za-z_]\w*(\^\d+)?([*/][A-Za-z_]\w*(\^\d+)?)*$`)

// SourceUnit returns u with the name that a type in Arc source has for it, such as
// kg/m/s^2 for kg/(m·s²), or nil when source has none.
func SourceUnit(u *Unit) *Unit {
	var top, bottom []string
	factors := split(u.Name, u.Scale != 0)
	above := lo.CountBy(factors, func(f factor) bool { return f.power > 0 })
	if above == 1 && factors[0].power == 1 {
		// A type names (mV/V)/psi as mV/V/psi.
		factors = append(split(factors[0].unit.Symbol, true), factors[1:]...)
	}
	for _, f := range factors {
		named := LiteralUnit(&Unit{Name: f.unit.Symbol})
		if named == nil {
			return nil
		}
		name := named.Name
		if n := math.Abs(f.power); n != 1 {
			name += "^" + strconv.FormatFloat(n, 'g', -1, 64)
		}
		if f.power > 0 {
			top = append(top, name)
		} else {
			bottom = append(bottom, "/"+name)
		}
	}
	name := strings.Join(top, "*") + strings.Join(bottom, "")
	return sourceUnit(u, typeUnit.MatchString, name)
}

// LiteralUnit returns u with the name that it has after a number in Arc source, such as
// um for µm, or nil when it has none.
func LiteralUnit(u *Unit) *Unit { return sourceUnit(u, validate.IsIdentifier) }

// sourceUnit returns u with the first of its names and others that valid accepts.
func sourceUnit(u *Unit, valid func(string) bool, others ...string) *Unit {
	shared, _ := unit.Find(u.Name)
	names := []string{u.Name, shared.Symbol, superscripts.Replace(shared.Symbol)}
	for _, name := range slices.Concat(names, shared.Aliases, others) {
		if _, ok := NamedUnit(name); ok && valid(name) {
			named := *u
			named.Name = name
			return &named
		}
	}
	return nil
}

// ReadUnit returns the unit that text names in the rest of Synnax, or nil for no text.
// Text that names no unit gives one with no scale, which equals only itself.
func ReadUnit(text string) *Unit {
	if shared, ok := unit.Find(text); ok {
		return fromShared(shared)
	}
	if u := newUnit(written(text, false)); u == nil || u.Scale != 0 {
		return u
	}
	return &Unit{Name: strings.TrimSpace(text)}
}

// UnitKind returns what u measures, or "" when the shared list does not say. A product
// in N·m has no kind, because it can be a torque or an energy.
func UnitKind(u *Unit) unit.Kind {
	shared, ok := unit.Find(u.Name)
	if !ok || kindDimensions[shared.Kind] != u.Dimensions {
		return ""
	}
	return shared.Kind
}

// OperandUnit returns the unit that a value in a and a value in b convert to before the
// operator op, or nil when they keep their units. A product or a quotient keeps an
// angle or a ratio that only one of them names: %·V over V is in %, and so is mA over
// mA/%.
func OperandUnit(op string, a, b *Unit) *Unit {
	if TemperaturesDiffer(a, b) && comparisons.Contains(op) {
		return a
	}
	if UnitsIncompatible(a, b) || (op == "*" || op == "/") && !sameNumbers(a, b) {
		return nil
	}
	return CommonUnit(a, b)
}

// OperatorUnit returns the unit of a value in a and a value in b with the arithmetic
// operator op between them. Only the operands of "*" and "/" can measure two things.
// Units of one kind above and below the line cancel, and when all units cancel, the
// result is a plain number. from has the name of the units before they cancel, such as
// Hz·ms or psi·s/ms. The number converts from it to PlainNumber. It is nil when the
// number stays the same.
func OperatorUnit(op string, a, b *Unit) (unit, from *Unit) {
	power := 1.0
	switch op {
	case "*":
	case "/":
		power = -1
	default:
		return CommonUnit(a, b), nil
	}
	if b == nil || a == nil && op == "*" {
		return lo.CoalesceOrEmpty(a, b), nil
	}
	if common := OperandUnit(op, a, b); a != nil && common != nil {
		a, b = common, common
	}
	factors := multiply(multiply(nil, a, 1), b, power)
	kept, size := cancel(factors)
	if d, rest, ok := measure(kept); ok && d.IsZero() && !isNumbered(kept) {
		// Units of several kinds can cancel together, such as V·A/mW.
		kept, size = nil, size*rest
	}
	if math.Abs(size-1) >= sizeTolerance {
		from = &Unit{Name: nameOf(factors), Scale: size}
	}
	return newUnit(kept), from
}

// PlainNumber returns the unit of a number whose units cancel. It is the unit of no
// value: its name is only for messages.
func PlainNumber() *Unit { return &Unit{Name: "a plain number", Scale: 1} }

// PowerUnit returns the unit of a value in base raised to exponent.
func PowerUnit(base *Unit, exponent float64) *Unit {
	return newUnit(multiply(nil, base, exponent))
}

// UnitPer returns the unit of a value in u for each per, such as psi/s, or u when
// either is nil. Nothing converts, so ms per s is ms/s. It is nil for s per s, a plain
// number as in s / 1s.
func UnitPer(u, per *Unit) *Unit {
	if u == nil || per == nil {
		return u
	}
	return newUnit(multiply(multiply(nil, u, 1), per, -1))
}

// fromShared returns u as a unit of Arc. °C and °F get no scale, because a scale holds
// no offset.
func fromShared(u unit.Unit) *Unit {
	d, size := kindDimensions[u.Kind], u.Factor/u.Divisor
	if u.Kind == unit.KindTemperature &&
		math.Abs(u.Zero*size-absoluteZero) > sizeTolerance {
		return &Unit{Dimensions: d, Name: u.Symbol}
	}
	return sizedUnit(u.Symbol, d, size)
}

// sizedUnit returns the unit of a size in SI units. Arc counts time in ns.
func sizedUnit(name string, d Dimensions, size float64) *Unit {
	if d == DimTime {
		size *= nanosecondsPerSecond
	}
	return &Unit{Dimensions: d, Scale: size, Name: name}
}

// sameDimensions reports whether a and b measure the same. Hz and rpm differ, and so do
// mm and mm/rev, but torque times rpm is a power.
func sameDimensions(a, b Dimensions) bool { return withoutTurns(a) == withoutTurns(b) }

// withoutTurns returns d without an angle that is only a number: the mark of a torque,
// and an angle above the line of a unit that holds more than angle and time.
func withoutTurns(d Dimensions) Dimensions {
	if d == dimTorque ||
		d.Angle > 0 && d != (Dimensions{Angle: d.Angle, Time: d.Time}) {
		d.Angle = 0
	}
	return d
}

// factor is a unit raised to a power, such as s². Text that names no unit has a size of
// 0 / 0, which is NaN.
type factor struct {
	unit  unit.Unit
	power float64
}

// size returns the size of f in SI units.
func (f factor) size() float64 { return math.Pow(f.unit.Factor/f.unit.Divisor, f.power) }

// multiply returns factors times u raised to power. Like factors join.
func multiply(factors []factor, u *Unit, power float64) []factor {
	if u == nil {
		return factors
	}
	for _, f := range factorsIn(u.Name, u.Scale != 0) {
		_, i, ok := lo.FindIndexOf(factors, func(o factor) bool {
			return o.unit.Symbol == f.unit.Symbol
		})
		if !ok {
			i = len(factors)
			factors = append(factors, factor{unit: f.unit})
		}
		factors[i].power += f.power * power
	}
	return slices.DeleteFunc(factors, isGone)
}

// isGone reports whether f canceled.
func isGone(f factor) bool { return f.power == 0 }

// cancel returns factors without the units of one kind that stand above and below the
// line, and the size that they had, such as 1000 for the s/ms of psi·s/ms. Text that
// names no unit has no kind.
func cancel(factors []factor) (kept []factor, size float64) {
	// measures returns the kind and the power of f beside a unit of the kind other, and
	// the power of f in one unit of that kind.
	measures := func(f factor, other unit.Kind) (_ unit.Kind, power, each float64) {
		switch {
		case f.unit.Kind == unit.KindFrequency:
			return unit.KindTime, -f.power, 1
		case f.unit.Kind == unit.KindLength && other == unit.KindVolume:
			return unit.KindVolume, math.Trunc(f.power / 3), 3
		default:
			return f.unit.Kind, f.power, 1
		}
	}
	size = 1
	take := func(f *factor, n float64) {
		taken := factor{f.unit, math.Copysign(n, f.power)}
		f.power -= taken.power
		size *= taken.size()
	}
	kept = slices.Clone(factors)
	for i := range kept {
		for j := range i {
			a, b := &kept[i], &kept[j]
			kindA, powerA, eachA := measures(*a, b.unit.Kind)
			kindB, powerB, eachB := measures(*b, a.unit.Kind)
			if kindA == "" || kindA != kindB || powerA*powerB >= 0 {
				continue
			}
			shared := min(math.Abs(powerA), math.Abs(powerB))
			take(a, shared*eachA)
			take(b, shared*eachB)
		}
	}
	return slices.DeleteFunc(kept, isGone), size
}

var (
	superscripts = strings.NewReplacer("²", "^2", "³", "^3", "*", "·")
	exponents    = map[float64]string{1: "", 2: "²", 3: "³"}
	// parts matches each line and each factor in the name of a unit.
	parts = regexp.MustCompile(`/|(?:` + group + `|[^/·])+`)
	// ambiguous matches text such as W/m·K, where the K can go above or below the line.
	ambiguous = regexp.MustCompile(`/(?:` + group + `|[^/·()])+·`)
)

// group matches text in parentheses, such as the ((mV/V)·m) in psi/((mV/V)·m).
const group = `\((?:[^()]|\([^()]*\))*\)`

// factorsIn returns the factors that text names, such as kg, m^-1, and s^-2 for
// kg/(m·s²). A ratio that text names, such as mV/V, is one factor, so that a product
// keeps it when its other units cancel.
func factorsIn(text string, isArc bool) []factor {
	if ratio, ok := ratioIn(text, isArc); ok {
		return []factor{{unit: ratio, power: 1}}
	}
	whole, _ := unit.Find(text)
	factors := split(lo.CoalesceOrEmpty(whole.Symbol, text), isArc)
	if whole.Kind == unit.KindTorque {
		// The lb in ft·lb is a force.
		last := &factors[len(factors)-1].unit
		if force, ok := unit.Find(last.Symbol + "f"); ok {
			*last = force
		}
	}
	return factors
}

// written returns the factors of text that a person wrote. Math cancels units of one
// kind, so text that has one alone above the line, and another below it, names a ratio:
// mV/(V·psi) is mV/V over psi.
func written(text string, isArc bool) []factor {
	factors := factorsIn(text, isArc)
	for i := 1; i < len(factors) && factors[i].power < 0; i++ {
		name := nameOf([]factor{factors[0], factors[i]})
		if ratio, ok := ratioIn(name, isArc); ok {
			factors[0] = factor{ratio, 1}
			return slices.Delete(factors, i, i+1)
		}
	}
	return factors
}

// ratioIn returns the ratio of two sizes of one kind that text names, such as g/kg.
func ratioIn(text string, isArc bool) (unit.Unit, bool) {
	if u, _ := unit.Find(text); u.Kind == unit.KindBridgeRatio {
		return u, true
	}
	over, under, _ := strings.Cut(text, "/")
	a, _ := find(over, isArc)
	b, _ := find(under, isArc)
	d := kindDimensions[a.Kind]
	ratio := unit.Unit{
		Symbol:  a.Symbol + "/" + b.Symbol,
		Kind:    unit.KindBridgeRatio,
		Factor:  a.Factor * b.Divisor,
		Divisor: a.Divisor * b.Factor,
	}
	return ratio, !d.IsZero() && d == kindDimensions[b.Kind] &&
		ratio.Factor != ratio.Divisor && !isComposed(a) && !isComposed(b)
}

// isComposed reports whether the symbol of u names more than one unit, such as L/min.
func isComposed(u unit.Unit) bool { return strings.ContainsAny(u.Symbol, "/·") }

// find returns the unit that symbol names. Only Arc text can name a unit that only Arc
// has.
func find(symbol string, isArc bool) (unit.Unit, bool) {
	u, ok := unit.Find(symbol)
	if !ok && isArc {
		u, ok = own[symbol]
	}
	return u, ok
}

// split returns the factors of text, and two for text that is a ratio, such as mV/V.
func split(text string, isArc bool) []factor {
	name := superscripts.Replace(text)
	if ambiguous.MatchString(name) {
		return []factor{{unit: unit.Unit{Symbol: text}, power: 1}}
	}
	var factors []factor
	power := 1.0
	for _, part := range parts.FindAllString(name, -1) {
		if part == "/" {
			power = -1
			continue
		}
		factors = append(factors, factorsOf(part, power, isArc)...)
	}
	return factors
}

// factorsOf returns the factors of part, one unit or units in parentheses, in a name.
// power is 1 above the line and -1 below it.
func factorsOf(part string, power float64, isArc bool) []factor {
	symbol, isBelow := strings.TrimSpace(part), power < 0
	if i := strings.LastIndex(symbol, "^"); i >= 0 {
		if n, err := strconv.ParseFloat(symbol[i+1:], 64); err == nil {
			symbol, power = symbol[:i], n*power
		}
	}
	if symbol == "" || symbol == "1" {
		return nil
	}
	inner := strings.TrimSuffix(strings.TrimPrefix(symbol, "("), ")")
	if ratio, ok := ratioIn(inner, isArc); ok {
		return []factor{{ratio, power}}
	}
	var factors []factor
	u, _ := find(symbol, isArc)
	switch {
	case isComposed(u): // lpm is L/min.
		factors = factorsIn(u.Symbol, isArc)
	case isBelow && symbol == "("+inner+")":
		factors = split(inner, isArc)
	default:
		u.Symbol = lo.CoalesceOrEmpty(u.Symbol, symbol)
		factors = []factor{{u, 1}}
	}
	return lo.Map(factors, func(f factor, _ int) factor {
		return factor{f.unit, f.power * power}
	})
}

// numbersIn returns the powers of the angles and of the ratios in factors, which the SI
// counts as numbers, such as 0 and -1 for mA/%.
func numbersIn(factors []factor) (angles, ratios float64) {
	for _, f := range factors {
		switch kindDimensions[f.unit.Kind] {
		case dimAngle:
			angles += f.power
		case dimNone:
			ratios += f.power
		}
	}
	return angles, ratios
}

// sameNumbers reports whether a and b name the same powers of angles and of ratios.
func sameNumbers(a, b *Unit) bool {
	anglesA, ratiosA := numbersIn(multiply(nil, a, 1))
	anglesB, ratiosB := numbersIn(multiply(nil, b, 1))
	return anglesA == anglesB && ratiosA == ratiosB
}

// isNumbered reports whether factors name an angle or a ratio. The angle of an angular
// speed does not count, because N·m times rad/s is W.
func isNumbered(factors []factor) bool {
	angles, ratios := numbersIn(factors)
	times := lo.SumBy(factors, func(f factor) float64 {
		return lo.Ternary(f.unit.Kind == unit.KindTime, f.power, 0)
	})
	return ratios != 0 || angles != 0 && angles != -times
}

// newUnit returns the unit of factors, or nil for a number with no unit.
func newUnit(factors []factor) *Unit {
	if len(factors) == 0 {
		return nil
	}
	name := nameOf(factors)
	d, size, ok := measure(factors)
	if !ok {
		return &Unit{Name: name}
	}
	shared, ok := unit.Find(name)
	if ok && !isSize(shared, d, size) {
		// The list has another unit with this name: ft·lb is a torque, and not a length
		// times a mass.
		slices.Reverse(factors)
		ok, name = false, nameOf(factors)
	}
	if !ok {
		if d.IsZero() && math.Abs(size-1) < sizeTolerance && !isNumbered(factors) {
			return nil
		}
		if shared, ok = quantityOf(d, size); !ok || isNumbered(factors) {
			return sizedUnit(name, d, size)
		}
	}
	u := fromShared(shared)
	if u.Scale != 0 {
		u.Dimensions = d
	}
	return u
}

func isSize(u unit.Unit, d Dimensions, size float64) bool {
	return sameDimensions(kindDimensions[u.Kind], d) &&
		math.Abs(u.Factor/u.Divisor/size-1) < sizeTolerance
}

// quantityOf returns the listed unit of the dimensions d and of size, such as W for
// V·A. It returns none when d has more than one kind, such as a torque and an energy,
// or when it is one over a time, which does not have to be a frequency.
func quantityOf(d Dimensions, size float64) (unit.Unit, bool) {
	var kinds []unit.Kind
	for kind, dimensions := range kindDimensions {
		if !relative.Contains(kind) && sameDimensions(dimensions, d) {
			kinds = append(kinds, kind)
		}
	}
	if len(kinds) != 1 || d == dimFrequency {
		return unit.Unit{}, false
	}
	return lo.Find(listed, func(u unit.Unit) bool {
		return u.Kind == kinds[0] && isSize(u, d, size) && fromShared(u).Scale != 0
	})
}

// measure returns the dimensions and the size in SI units of factors. ok is false when
// Arc cannot hold them, such as half a length.
func measure(factors []factor) (d Dimensions, size float64, ok bool) {
	size = 1
	for _, f := range factors {
		size *= f.size()
	}
	ok = size > 0 && size <= math.MaxFloat64
	sum := func(of func(Dimensions) int8) int8 {
		total := lo.SumBy(factors, func(f factor) float64 {
			return f.power * float64(of(kindDimensions[f.unit.Kind]))
		})
		ok = ok && total == float64(int8(total))
		return int8(total)
	}
	d = Dimensions{
		Length:      sum(func(d Dimensions) int8 { return d.Length }),
		Mass:        sum(func(d Dimensions) int8 { return d.Mass }),
		Time:        sum(func(d Dimensions) int8 { return d.Time }),
		Current:     sum(func(d Dimensions) int8 { return d.Current }),
		Temperature: sum(func(d Dimensions) int8 { return d.Temperature }),
		Angle:       sum(func(d Dimensions) int8 { return d.Angle }),
		Count:       sum(func(d Dimensions) int8 { return d.Count }),
		Data:        sum(func(d Dimensions) int8 { return d.Data }),
	}
	return d, size, ok
}

// nameOf returns the text of factors, such as kg/(m·s²).
func nameOf(factors []factor) string {
	var top, bottom []string
	for _, f := range factors {
		n := math.Abs(f.power)
		exponent := "^" + strconv.FormatFloat(n, 'g', -1, 64)
		name := f.unit.Symbol
		if f.unit.Kind == unit.KindBridgeRatio && (len(factors) > 1 || f.power != 1) {
			name = "(" + name + ")"
		}
		name += lo.ValueOr(exponents, n, exponent)
		if f.power > 0 {
			top = append(top, name)
		} else {
			bottom = append(bottom, name)
		}
	}
	name, under := strings.Join(top, "·"), strings.Join(bottom, "·")
	if len(bottom) > 1 {
		under = "(" + under + ")"
	}
	if len(bottom) > 0 {
		under = "/" + under
	}
	return lo.CoalesceOrEmpty(name, "1") + under
}
