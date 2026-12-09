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
	"slices"
	"sync"
)

var (
	defaultTLS13Suites      = slices.Clone(tls13Suites)
	defaultTLS13SuitesNoAES = slices.Clone(tls13SuitesNoAES)
)

// TLS13Suites returns the TLS 1.3 cipher suite lists of the process.
func TLS13Suites() (suites, suitesNoAES []uint16) {
	return slices.Clone(tls13Suites), slices.Clone(tls13SuitesNoAES)
}

// DefaultTLS13Suites returns the TLS 1.3 cipher suite lists of crypto/tls when the test
// binary started.
func DefaultTLS13Suites() (suites, suitesNoAES []uint16) {
	return slices.Clone(defaultTLS13Suites), slices.Clone(defaultTLS13SuitesNoAES)
}

// SetTLS13Suites sets both TLS 1.3 cipher suite lists of the process to suites.
func SetTLS13Suites(suites []uint16) {
	tls13Suites = slices.Clone(suites)
	tls13SuitesNoAES = slices.Clone(suites)
}

// ResetTLS13Suites restores the default TLS 1.3 cipher suite lists, so that a later
// cnsa2 provider restricts them again.
func ResetTLS13Suites() {
	tls13Suites = slices.Clone(defaultTLS13Suites)
	tls13SuitesNoAES = slices.Clone(defaultTLS13SuitesNoAES)
	restrictOnce = sync.Once{}
	restrictErr = nil
}
