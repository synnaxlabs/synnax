// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build tlsoverlay

package security_test

import "crypto/tls"

// tlsOverlay is true when core/go.sh built the specs, so a cnsa2 provider can limit the
// TLS 1.3 cipher suites of the process.
const tlsOverlay = true

// setTLS13Suites sets the TLS 1.3 cipher suites of the process to suites.
func setTLS13Suites(suites []uint16) { tls.SetCipherSuitesTLS13(suites) }

// resetTLS13Suites restores the TLS 1.3 cipher suites of the Go toolchain.
func resetTLS13Suites() { tls.ResetCipherSuitesTLS13() }
