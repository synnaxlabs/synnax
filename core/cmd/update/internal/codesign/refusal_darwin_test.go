// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package codesign_test

import . "github.com/onsi/gomega"

const (
	noSignature = "code object is not signed at all"
	otherSigner = "test-requirement: code failed to satisfy specified code requirement(s)"
)

// These match the refusal of each kind of binary, in the words of codesign.
var (
	// Go signs a binary for Apple silicon with no identity, and signs none for Intel.
	refuseUnsigned      = MatchError(Or(Equal(otherSigner), Equal(noSignature)))
	refuseText          = MatchError(noSignature)
	refuseOtherCompany  = MatchError(otherSigner)
	refuseChangedBinary = MatchError(
		"invalid signature (code or signature have been modified)",
	)
)

// otherCompanyBinary returns the path of a binary that another company signed.
func otherCompanyBinary() string { return "/bin/ls" }
