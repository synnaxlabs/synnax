// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package opcua

import (
	"uuid"

	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
)

// deviceMake is the make of an OPC UA device.
const deviceMake = "opc"

// properties holds the fields of OPC UA device properties that the Core reads.
type properties struct {
	Connection struct {
		Password          string `json:"password"`
		ClientCertificate string `json:"client_certificate"`
		ServerCertificate string `json:"server_certificate"`
	} `json:"connection"`
}

// connectionOf returns the connection properties of dev, and false when dev is not an
// OPC UA device or has no connection.
func connectionOf(dev *device.Device) (properties, bool) {
	var props properties
	if dev.Make != deviceMake || dev.Properties.Unmarshal(&props) != nil {
		return properties{}, false
	}
	return props, true
}

// keys returns the keys that values parse to, skipping each value that is not a key.
func keys(values ...string) []uuid.UUID {
	var out []uuid.UUID
	for _, v := range values {
		if key, err := uuid.Parse(v); err == nil {
			out = append(out, key)
		}
	}
	return out
}
