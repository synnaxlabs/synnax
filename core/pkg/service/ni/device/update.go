// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package device

import (
	"context"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// ApplyUpdate replaces the field group that update carries on the device stored under
// key and keeps the other group as stored. An identity update without hardware keeps
// the stored hardware. It applies the group as one set action per field, so subscribers
// to the action channel see the write. It returns an error wrapping query.ErrNotFound
// when no device is stored under key and a validation error when update is invalid.
func (w Writer) ApplyUpdate(ctx context.Context, key Key, update Update) error {
	acts, err := update.actions()
	if err != nil {
		return err
	}
	return w.Apply(ctx, key, acts...)
}

// actions returns one set action for each field of the group that u replaces.
func (u Update) actions() ([]Action, error) {
	set := func(path string, value any) Action {
		return NewSetAction(SetPayload{Path: []string{path}, Value: value})
	}
	switch v := u.Variant.(type) {
	case IdentityUpdate:
		if err := v.Validate(); err != nil {
			return nil, err
		}
		// A typed nil pointer would set the zero value, so an absent value sets null.
		var serial, chassis any
		if v.Serial != nil {
			serial = *v.Serial
		}
		if v.Chassis != nil {
			chassis = *v.Chassis
		}
		acts := []Action{
			set("rack", v.Rack),
			set("serial", serial),
			set("resource_name", v.ResourceName),
			set("alias", v.Alias),
			set("model", v.Model),
			set("chassis", chassis),
		}
		if v.Hardware != nil {
			acts = append(acts, set("hardware", *v.Hardware))
		}
		return acts, nil
	case ConfigurationUpdate:
		if err := v.Validate(); err != nil {
			return nil, err
		}
		var identifier any
		if v.Identifier != nil {
			identifier = *v.Identifier
		}
		return []Action{
			set("name", v.Name),
			set("identifier", identifier),
			set("analog_input", v.AnalogInput),
			set("analog_output", v.AnalogOutput),
			set("counter_input", v.CounterInput),
			set("digital_input", v.DigitalInput),
			set("digital_output", v.DigitalOutput),
		}, nil
	default:
		return nil, errors.Wrapf(
			validate.ErrValidation,
			"device update has no field group",
		)
	}
}
