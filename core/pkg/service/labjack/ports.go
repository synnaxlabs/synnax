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
	"context"
	"strconv"
	"strings"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// lines are the digital lines of a port, which DIO numbers from offset.
type lines struct {
	prefix               string
	first, count, offset int
}

// digitalOutputs are the digital lines that each model can drive. FIO0 to FIO3 of a T4
// are analog inputs only.
var digitalOutputs = map[device.Model][]lines{
	device.ModelT4: {{"FIO", 4, 4, 0}, {"EIO", 0, 8, 8}, {"CIO", 0, 4, 16}},
	device.ModelT7: {
		{"FIO", 0, 8, 0}, {"EIO", 0, 8, 8}, {"CIO", 0, 4, 16}, {"MIO", 0, 3, 20},
	},
	device.ModelT8: {{"FIO", 0, 8, 0}, {"EIO", 0, 8, 8}, {"CIO", 0, 4, 16}},
}

// outputPorts are the names of the ports that an output channel can write to.
type outputPorts struct{ analog, digital set.Set[string] }

var outputPortsOf = func() map[device.Model]outputPorts {
	byModel := make(map[device.Model]outputPorts, len(digitalOutputs))
	for model, groups := range digitalOutputs {
		p := outputPorts{analog: set.New("DAC0", "DAC1"), digital: set.New[string]()}
		for _, g := range groups {
			for i := g.first; i < g.first+g.count; i++ {
				p.digital.Add(
					g.prefix+strconv.Itoa(i), "DIO"+strconv.Itoa(g.offset+i),
				)
			}
		}
		byModel[model] = p
	}
	return byModel
}()

// resolveWrite refuses a channel of c whose port is not an output of the model of its
// device, unless stored has the channel with that port.
func (s *Service) resolveWrite(
	ctx context.Context,
	snap gorp.Snapshot,
	_ string,
	stored, c *WriteConfig,
) (func(context.Context, gorp.Tx) error, error) {
	check := func(c *WriteConfig, keep config.Keep) error {
		model, _, err := s.modelOf(ctx, snap, c.Device)
		if err != nil {
			return err
		}
		return validateOutputPorts(model, c, keep)
	}
	keep, err := config.Ratchet(stored, c, check)
	if err != nil {
		return nil, err
	}
	return nil, check(c, keep)
}

// validateOutputPorts returns an error for each channel of c whose port is not an
// output of model and that keep does not keep. The case of a port does not matter, as
// for the device. A model with no known ports passes.
func validateOutputPorts(model device.Model, c *WriteConfig, keep config.Keep) error {
	ports, ok := outputPortsOf[model]
	if !ok {
		return nil
	}
	v := validate.New()
	for i, ch := range c.Channels {
		if ch.Variant == nil {
			continue
		}
		kind, names := "a digital", ports.digital
		if _, analog := ch.Variant.(AnalogWriteChannel); analog {
			kind, names = "an analog", ports.analog
		}
		port := ch.Base().Port
		if names.Contains(strings.ToUpper(port)) {
			continue
		}
		err := validate.PathedError(
			validate.Errorf(
				"%q is not %s output of a %s",
				port, kind, strings.ToUpper(string(model)),
			),
			"channels", strconv.Itoa(i), "port",
		)
		if keep == nil || !keep(err) {
			v.Exec(func() error { return err })
		}
	}
	return v.Error()
}
