// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package device

import (
	"crypto/x509"
	"encoding/pem"
	"regexp"
	"strings"

	"github.com/synnaxlabs/x/validate"
)

var ipv4 = regexp.MustCompile(`^[0-9]+(\.[0-9]+){3}$`)

// NormalHost returns host with no leading zeros in the parts of an IPv4 address, and
// any other host as it is. It returns a validation error when a part has another value
// in octal than in decimal, as v0.62.1 read such a part by the rules of its system. The
// error does not hold host.
func NormalHost(host string) (string, error) {
	if !ipv4.MatchString(host) {
		return host, nil
	}
	parts := strings.Split(host, ".")
	for i, part := range parts {
		digits := strings.TrimLeft(part, "0")
		if digits == part {
			continue
		}
		if len(digits) > 1 || digits > "7" {
			return "", validate.Errorf(
				"a part of its address starts with a zero and can mean two addresses",
			)
		}
		parts[i] = digits
		if digits == "" {
			parts[i] = "0"
		}
	}
	return strings.Join(parts, "."), nil
}

// Certificates returns the PEM of each certificate of data that parses, in order, or
// an empty string when none does. It skips every other block, as v0.62.1 did.
func Certificates(data []byte) string {
	var out strings.Builder
	for {
		var block *pem.Block
		if block, data = pem.Decode(data); block == nil {
			return out.String()
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		if _, err := x509.ParseCertificate(block.Bytes); err == nil {
			out.Write(pem.EncodeToMemory(block))
		}
	}
}
