// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package security

// FIPSMode returns whether FIPS mode is on for the --fips setting, nil when nothing
// sets it, and the FIPS mode of the operating system. conflict is true when the system
// is in FIPS mode and the setting is false, which the next release refuses.
func FIPSMode(setting *bool, system bool) (on, conflict bool) {
	set := setting != nil && *setting
	return set || system, system && setting != nil && !*setting
}
