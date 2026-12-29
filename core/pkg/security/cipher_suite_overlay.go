// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build tlsoverlay

package security

import "crypto/tls"

// restrictCipherSuites makes every TLS 1.3 handshake of the process use only
// TLS_AES_256_GCM_SHA384, which CNSA 2.0 requires, with and without FIPS 140-3 mode. It
// applies to clients as well as servers, and must run before the process starts any TLS
// handshake. crypto/tls has no setting for TLS 1.3 cipher suites, so core/go.sh adds
// one with a build overlay until crypto/tls can express CNSA 2.0 (golang/go#79406).
func restrictCipherSuites() error {
	tls.SetCipherSuitesTLS13([]uint16{cnsa2Suite})
	return nil
}
