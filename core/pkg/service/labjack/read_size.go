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
	"strconv"
	"strings"

	"github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	"github.com/synnaxlabs/x/set"
)

// deviceCJCSource is the CJC source that reads the temperature sensor of the device.
const deviceCJCSource = "TEMPERATURE_DEVICE_K"

// readRegisters returns the number of registers that the Driver reads for c on a
// device of model: the port of each enabled channel, then each CJC register of an
// enabled thermocouple that no earlier register reads.
func readRegisters(c ReadConfig, model device.Model) int {
	var (
		count int
		read  = make(set.Set[string])
		cjcs  []string
	)
	for _, ch := range c.Channels {
		if ch.Base().Disabled {
			continue
		}
		count++
		read.Add(ch.Base().Port)
		if tc, ok := ch.Variant.(ThermocoupleReadChannel); ok {
			cjcs = append(cjcs, cjcRegister(tc, model))
		}
	}
	for _, cjc := range cjcs {
		if !read.Contains(cjc) {
			read.Add(cjc)
			count++
		}
	}
	return count
}

// cjcRegister returns the register that reads the CJC of tc on a device of model. A T8
// has a temperature sensor at each AIN terminal.
func cjcRegister(tc ThermocoupleReadChannel, model device.Model) string {
	if model == device.ModelT8 && tc.CJCSource == deviceCJCSource {
		index, err := strconv.Atoi(strings.TrimPrefix(tc.Port, "AIN"))
		if err == nil {
			return "TEMPERATURE" + strconv.Itoa(index)
		}
	}
	return tc.CJCSource
}
