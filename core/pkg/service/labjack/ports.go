// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package labjack

import (
	"slices"
	"strconv"
	"strings"

	"github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	"github.com/synnaxlabs/x/validate"
)

// portKind is the letters that start the name of each port of one kind.
type portKind string

const (
	portKindAnalogInput  portKind = "AIN"
	portKindAnalogOutput portKind = "DAC"
	portKindDigital      portKind = "DIO"
)

// parse returns the number of port, whose name can leave out the letters of k.
func (k portKind) parse(port string) (uint16, error) {
	n, err := strconv.ParseUint(strings.TrimPrefix(port, string(k)), 10, 16)
	if err != nil {
		return 0, validate.Errorf(
			"%q is not one of the %s ports that the channel can use", port, k,
		)
	}
	return uint16(n), nil
}

func (k portKind) name(number uint16) string {
	return string(k) + strconv.FormatUint(uint64(number), 10)
}

// portRange is the first and the last number of ports in sequence.
type portRange struct{ first, last uint16 }

// ports holds the ports of each model. AIN48 to AIN127 of a T7 are on a Mux80.
var ports = map[device.Model]map[portKind][]portRange{
	device.ModelT4: {
		portKindAnalogInput:  {{0, 11}},
		portKindAnalogOutput: {{0, 1}},
		portKindDigital:      {{4, 19}},
	},
	device.ModelT7: {
		portKindAnalogInput:  {{0, 13}, {48, 127}},
		portKindAnalogOutput: {{0, 1}},
		portKindDigital:      {{0, 22}},
	},
	device.ModelT8: {
		portKindAnalogInput:  {{0, 7}},
		portKindAnalogOutput: {{0, 1}},
		portKindDigital:      {{0, 19}},
	},
}

// The inputs of a T4 have fixed ranges: ±10 V up to t4LastHighVoltage, and 0 V to 2.5 V
// on the others.
const (
	t4LastHighVoltage uint16  = 3
	t4HighVoltage     float64 = 10
	t4LowVoltage      float64 = 2.5
)

func hasPort(model device.Model, kind portKind, number uint16) bool {
	return slices.ContainsFunc(ports[model][kind], func(r portRange) bool {
		return r.first <= number && number <= r.last
	})
}

// sameTerminal returns the ports of model on the terminal of port. A T4 has terminals
// that are an analog input and a digital port, such as AIN4 and DIO4 on FIO4.
func sameTerminal(model device.Model, port string) []string {
	if model != device.ModelT4 {
		return nil
	}
	kind, other := portKindAnalogInput, portKindDigital
	if !strings.HasPrefix(port, string(kind)) {
		kind, other = other, kind
	}
	n, err := kind.parse(port)
	if err != nil || !hasPort(model, kind, n) || !hasPort(model, other, n) {
		return nil
	}
	return []string{other.name(n)}
}
