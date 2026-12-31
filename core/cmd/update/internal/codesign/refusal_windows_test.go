// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package codesign_test

import (
	"os"
	"path/filepath"
	"syscall"

	. "github.com/onsi/gomega"
	"golang.org/x/sys/windows"
)

// These match the refusal of each kind of binary, with the codes of Windows.
var (
	refuseUnsigned = MatchError(syscall.Errno(windows.TRUST_E_NOSIGNATURE))
	refuseText     = MatchError(
		syscall.Errno(windows.TRUST_E_SUBJECT_FORM_UNKNOWN),
	)
	refuseOtherCompany = MatchError(
		HaveSuffix(" signed it, and not Synnax Labs, Inc."),
	)
	refuseChangedBinary = MatchError(syscall.Errno(windows.TRUST_E_BAD_DIGEST))
)

// otherCompanyBinary returns the path of a binary that another company signed.
func otherCompanyBinary() string {
	return filepath.Join(os.Getenv("SystemRoot"), "explorer.exe")
}
