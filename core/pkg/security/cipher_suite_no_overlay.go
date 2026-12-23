// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build !tlsoverlay

package security

import (
	"crypto/tls"

	"github.com/synnaxlabs/x/errors"
)

// restrictCipherSuites fails: only a Core built with core/go.sh can limit its TLS 1.3
// cipher suites.
func restrictCipherSuites() error {
	return errors.Newf(
		"--key-exchange=cnsa2 needs a release build of the Core. This build cannot "+
			"limit TLS 1.3 to %s. Use a release build, or a different "+
			"--key-exchange (%s)",
		tls.CipherSuiteName(cnsa2Suite),
		KeyExchangeModes,
	)
}
