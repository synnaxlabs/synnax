// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package security

import xos "github.com/synnaxlabs/x/os"

// SystemFIPS reports whether the operating system runs in FIPS mode.
func SystemFIPS() (bool, error) {
	return xos.ReadBoolFile("/proc/sys/crypto/fips_enabled")
}
