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
	"crypto/fips140"
	"crypto/tls"
	"slices"
	"sync"
	_ "unsafe"

	"github.com/synnaxlabs/x/errors"
)

// crypto/tls has no setting for TLS 1.3 cipher suites. A server picks the first suite
// of these lists that the client offers, and a client offers these lists. This is a
// workaround until crypto/tls profiles (golang/go#79043) can express CNSA 2.0.
//
//go:linkname tls13Suites crypto/tls.defaultCipherSuitesTLS13
var tls13Suites []uint16

//go:linkname tls13SuitesNoAES crypto/tls.defaultCipherSuitesTLS13NoAES
var tls13SuitesNoAES []uint16

var restrictMu sync.Mutex

// cnsa2Suite is the one TLS 1.3 cipher suite that CNSA 2.0 permits.
const cnsa2Suite = tls.TLS_AES_256_GCM_SHA384

// restrictCipherSuites makes every TLS 1.3 handshake of the process use only
// TLS_AES_256_GCM_SHA384, which CNSA 2.0 requires. It applies to clients as well as
// servers. It must run before the process starts any TLS handshake, and is safe to
// call more than once.
func restrictCipherSuites() error {
	restrictMu.Lock()
	defer restrictMu.Unlock()
	if fips140.Enabled() {
		return errors.New(
			"--key-exchange=cnsa2 cannot run with GODEBUG fips140 on. In FIPS 140-3 " +
				"mode, Go negotiates TLS_AES_128_GCM_SHA256 first, and the Core cannot " +
				"change that list. Turn off fips140 or use a different --key-exchange",
		)
	}
	if !slices.Contains(tls13Suites, cnsa2Suite) ||
		!slices.Contains(tls13SuitesNoAES, cnsa2Suite) {
		return errors.Newf(
			"--key-exchange=cnsa2 cannot limit TLS 1.3 to %s: this Go runtime "+
				"(crypto/tls) does not hold the cipher suite lists that the Core expects",
			tls.CipherSuiteName(cnsa2Suite),
		)
	}
	tls13Suites = []uint16{cnsa2Suite}
	tls13SuitesNoAES = []uint16{cnsa2Suite}
	return nil
}
