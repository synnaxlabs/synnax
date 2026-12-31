// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package modbus

import (
	"slices"
	"strconv"
	"strings"

	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/telem"
)

// form is how the address of a location holds its value.
type form uint8

const (
	// singleForm is one coil or discrete input.
	singleForm form = iota
	// wholeForm is a number in one or more registers.
	wholeForm
	// bitForm is one bit of a register.
	bitForm
	// stringForm is text in one or more registers.
	stringForm
)

// place is a Modbus table, the direction, and whether a register gives its whole value
// or one bit. Its text starts each channel map key that the 0.59 to 0.62 Console and
// Python client wrote. The address follows, and then the data type or the bit.
type place string

const (
	coilInput             place = "coil-input"
	discreteInput         place = "discrete-input"
	holdingRegisterInput  place = "holding-register-input"
	holdingBitInput       place = "holding-register-bit-input"
	inputRegisterInput    place = "register-input"
	inputBitInput         place = "register-bit-input"
	coilOutput            place = "coil-output"
	holdingRegisterOutput place = "holding-register-output"
	holdingBitOutput      place = "holding-register-bit-output"
)

// places maps each place to the form of its values. A string is also at the place of a
// whole register.
var places = map[place]form{
	coilInput:             singleForm,
	discreteInput:         singleForm,
	holdingRegisterInput:  wholeForm,
	holdingBitInput:       bitForm,
	inputRegisterInput:    wholeForm,
	inputBitInput:         bitForm,
	coilOutput:            singleForm,
	holdingRegisterOutput: wholeForm,
	holdingBitOutput:      bitForm,
}

// location is a comparable form of the value that an entry reads or writes.
type location struct {
	place    place
	form     form
	address  uint16
	dataType telem.NumericDataType
	bit      uint8
}

// parseKey returns the location that a channel map key names. The location of a whole
// register has no data type when its key has none. ok is false when key does not parse.
func parseKey(key string) (loc location, ok bool) {
	parts := strings.Split(strings.ReplaceAll(key, "_", "-"), "-")
	i := slices.IndexFunc(parts, func(s string) bool {
		_, err := strconv.ParseUint(s, 10, 16)
		return err == nil
	})
	if i < 0 || len(parts) > i+2 {
		return loc, false
	}
	loc.place = place(strings.Join(parts[:i], "-"))
	if loc.form, ok = places[loc.place]; !ok {
		return loc, false
	}
	addr, err := strconv.ParseUint(parts[i], 10, 16)
	if err != nil {
		return loc, false
	}
	loc.address = uint16(addr)
	if len(parts) == i+1 {
		return loc, loc.form != bitForm
	}
	switch last := parts[i+1]; {
	case loc.form == singleForm:
		return loc, false
	case loc.form == bitForm:
		bit, err := strconv.ParseUint(last, 10, 8)
		loc.bit = uint8(bit)
		return loc, err == nil
	case last == "string":
		loc.form = stringForm
		return loc, loc.place != holdingRegisterOutput
	default:
		loc.dataType = telem.NumericDataType(last)
		return loc, loc.dataType.IsValid()
	}
}

func wholeLocation(p place, addr uint16, v RegisterValue) location {
	return location{
		place:    p,
		form:     wholeForm,
		address:  addr,
		dataType: telem.NumericDataType(v.DataType),
	}
}

// readLocation returns the location that ch reads. ok is false when ch has no variant.
func readLocation(ch ReadChannel) (loc location, ok bool) {
	switch v := ch.Variant.(type) {
	case CoilReadChannel:
		return location{place: coilInput, address: v.Address}, true
	case DiscreteInputReadChannel:
		return location{place: discreteInput, address: v.Address}, true
	case HoldingRegisterBitReadChannel:
		return location{
			place: holdingBitInput, form: bitForm, address: v.Address, bit: v.Bit,
		}, true
	case InputRegisterBitReadChannel:
		return location{
			place: inputBitInput, form: bitForm, address: v.Address, bit: v.Bit,
		}, true
	case HoldingRegisterReadChannel:
		return wholeLocation(holdingRegisterInput, v.Address, v.RegisterValue), true
	case InputRegisterReadChannel:
		return wholeLocation(inputRegisterInput, v.Address, v.RegisterValue), true
	case HoldingRegisterStringReadChannel:
		return location{
			place: holdingRegisterInput, form: stringForm, address: v.Address,
		}, true
	case InputRegisterStringReadChannel:
		return location{
			place: inputRegisterInput, form: stringForm, address: v.Address,
		}, true
	}
	return loc, false
}

// writeLocation returns the location that ch writes. ok is false when ch has no
// variant.
func writeLocation(ch WriteChannel) (loc location, ok bool) {
	switch v := ch.Variant.(type) {
	case CoilWriteChannel:
		return location{place: coilOutput, address: v.Address}, true
	case HoldingRegisterWriteChannel:
		return wholeLocation(holdingRegisterOutput, v.Address, v.RegisterValue), true
	case HoldingRegisterBitWriteChannel:
		return location{
			place: holdingBitOutput, form: bitForm, address: v.Address, bit: v.Bit,
		}, true
	}
	return loc, false
}

var shortDataType = strings.NewReplacer("uint", "u", "int", "i", "float", "f")

// name returns what the default name of the channel of l says about it, such as
// holding_register_input_3_u16.
func (l location) name() string {
	name := strings.ReplaceAll(string(l.place), "-", "_") +
		"_" + strconv.Itoa(int(l.address))
	if l.form == stringForm {
		return name + "_str"
	}
	if l.form == bitForm {
		return name + "_" + strconv.Itoa(int(l.bit))
	}
	if l.form == wholeForm {
		return name + "_" + shortDataType.Replace(string(l.dataType))
	}
	return name
}

// newDataType returns the data type of a new channel for l.
func (l location) newDataType() telem.DataType {
	if l.form == stringForm {
		return telem.StringT
	}
	if l.form == wholeForm {
		return telem.DataType(l.dataType)
	}
	return telem.Uint8T
}

// channelTypes returns the data types that the channel of l may have.
func (l location) channelTypes() []telem.DataType {
	if l.form == stringForm {
		return []telem.DataType{telem.StringT}
	}
	if l.form == wholeForm {
		return config.NumberTypes(telem.DataType(l.dataType))
	}
	if l.place == coilOutput || l.place == holdingBitOutput {
		return config.SwitchTypes()
	}
	return config.DigitalTypes()
}
