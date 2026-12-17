// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package password

import (
	"fmt"
	"unicode/utf8"

	"github.com/synnaxlabs/x/validate"
	"golang.org/x/text/secure/precis"
)

// maxUsernameLength is the most Unicode characters a username may hold after its case
// is folded.
const maxUsernameLength = 64

// enforceUsername returns name as the Core stores it: with the width, normalization,
// and directionality rules of the RFC 8265 UsernameCasePreserved profile applied, and
// its case kept. It returns a validation error that names the rule name breaks.
func enforceUsername(name string) (string, error) {
	if name == "" {
		return "", usernameError("required")
	}
	enforced, err := precis.UsernameCasePreserved.String(name)
	if err != nil {
		return "", usernameError(
			"must not contain spaces, control characters, or other forbidden characters",
		)
	}
	if utf8.RuneCountInString(foldUsername(enforced)) > maxUsernameLength {
		return "", usernameError(
			fmt.Sprintf("must be at most %d characters", maxUsernameLength),
		)
	}
	return enforced, nil
}

func usernameError(msg string) error {
	return validate.PathedError(validate.Errorf("%s", msg), "username")
}

// SameUsername reports whether a and b are the same username: equal, or equal after the
// username rule folds their case.
func SameUsername(a, b string) bool {
	if a == b {
		return true
	}
	key := foldUsername(a)
	return key != "" && key == foldUsername(b)
}

// foldUsername returns the key that compares usernames without case under the RFC 8265
// UsernameCaseMapped profile. It returns "" for a name the profile refuses, so such a
// name matches only itself.
func foldUsername(name string) string {
	key, err := precis.UsernameCaseMapped.CompareKey(name)
	if err != nil {
		return ""
	}
	return key
}
