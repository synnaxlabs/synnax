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
	"github.com/synnaxlabs/alamos"
	"go.uber.org/zap"
)

// ResolveFIPSMode returns whether FIPS mode is on for the --fips setting, nil when
// nothing sets it, and the FIPS mode that system reports, such as SystemFIPS. It logs a
// warning when system fails, which counts as not in FIPS mode, and when the system is
// in
// FIPS mode and the setting is false, which the next release refuses.
func ResolveFIPSMode(
	ins alamos.Instrumentation,
	setting *bool,
	system func() (bool, error),
) bool {
	on, err := system()
	if err != nil {
		ins.L.Warn(
			"failed to read the FIPS mode of the operating system",
			zap.Error(err),
		)
	}
	if on && setting != nil && !*setting {
		ins.L.Warn(
			"the operating system is in FIPS mode, so the next release will not " +
				"start with --fips=false. Remove the setting",
		)
	}
	return on || (setting != nil && *setting)
}
