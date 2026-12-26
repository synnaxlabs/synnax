// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cert

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/base32"
	"encoding/hex"
	"strings"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

const (
	// codeBytes is how many bytes of a fingerprint a code holds. To make another CA
	// with the code of a given one takes about 2^80 keys.
	codeBytes = 10
	codeGroup = 4
)

// Fingerprint returns the SHA-256 of c, in hexadecimal with small letters.
func Fingerprint(c *x509.Certificate) string {
	sum := sha256.Sum256(c.Raw)
	return hex.EncodeToString(sum[:])
}

// Code returns the short form of the fingerprint of a CA, which a person compares on
// two screens, such as K7QF-2M5D-XH4T-6RWC. It is the start of the fingerprint in
// base 32 (RFC 4648), which has no 0, 1, 8, or 9. It returns validate.ErrValidation
// when fingerprint is not the result of Fingerprint.
func Code(fingerprint string) (string, error) {
	sum, err := hex.DecodeString(fingerprint)
	if err != nil || len(sum) != sha256.Size {
		return "", errors.Wrapf(
			validate.ErrValidation,
			"%q is not a SHA-256 in hexadecimal",
			fingerprint,
		)
	}
	text := base32.StdEncoding.EncodeToString(sum[:codeBytes])
	groups := make([]string, 0, len(text)/codeGroup)
	for i := 0; i < len(text); i += codeGroup {
		groups = append(groups, text[i:i+codeGroup])
	}
	return strings.Join(groups, "-"), nil
}
