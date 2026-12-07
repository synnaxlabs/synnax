// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v0 holds the version 0 format of a stored LabJack device, which is the
// current format.
package v0

import (
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/validate"
)

var _ gorp.Entry[Key] = Device{}

// CustomTypeName gives devices a table prefix that cannot collide with the legacy
// device table or another integration's device.
func (Device) CustomTypeName() string { return "labjack_device" }

// GorpKey returns the key of the device.
func (d Device) GorpKey() Key { return d.Key }

// ResourceID returns the resource ID of the device.
func (d Device) ResourceID() resource.ID {
	return resource.ID{Type: resource.TypeLabjackDevice, Key: d.Key.String()}
}

// ValidatePorts returns a validation error when the ports of d are for another model
// than d.
func (d Device) ValidatePorts() error {
	v := validate.New("device")
	v.Ternaryf(
		"ports",
		d.Ports.Model() != d.Model,
		"are for %s, not %s",
		d.Ports.Model(),
		d.Model,
	)
	return v.Error()
}
