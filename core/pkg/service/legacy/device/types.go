// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package device

import v2 "github.com/synnaxlabs/synnax/pkg/service/legacy/device/versions/v2"

// Key is the key of a legacy device.
type Key = v2.Key

// StatusDetails holds the details of the status of a legacy device.
type StatusDetails = v2.StatusDetails

// Status is the status of a legacy device.
type Status = v2.Status

// Device is a legacy device, as the last version of the device table stores it.
type Device = v2.Device
