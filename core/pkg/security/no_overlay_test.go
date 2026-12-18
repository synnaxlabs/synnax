// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build !tlsoverlay

package security_test

// tlsOverlay is false when plain go test built the specs, so a cnsa2 provider fails.
const tlsOverlay = false

// setTLS13Suites needs the overlay of core/go.sh.
func setTLS13Suites([]uint16) { panic("setTLS13Suites needs core/go.sh") }

// resetTLS13Suites has nothing to restore without the overlay of core/go.sh.
func resetTLS13Suites() {}
