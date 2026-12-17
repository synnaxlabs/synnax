// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package security

import (
	"github.com/synnaxlabs/x/errors"
	"golang.org/x/sys/windows/registry"
)

// SystemFIPS reports whether the operating system runs in FIPS mode.
func SystemFIPS() (bool, error) {
	k, err := registry.OpenKey(
		registry.LOCAL_MACHINE,
		`SYSTEM\CurrentControlSet\Control\Lsa\FipsAlgorithmPolicy`,
		registry.QUERY_VALUE,
	)
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer func() { _ = k.Close() }()
	enabled, _, err := k.GetIntegerValue("Enabled")
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	return enabled == 1, err
}
