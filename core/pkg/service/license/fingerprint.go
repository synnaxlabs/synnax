// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package license

import (
	"crypto/pbkdf2"
	"crypto/sha512"
	"encoding/hex"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/synnaxlabs/x/errors"
	"golang.org/x/crypto/argon2"
)

const (
	// schemeArgon2id hashes each hardware address with Argon2id. Its hashes appear in a
	// Fingerprint as bare hex.
	schemeArgon2id uint8 = 1
	// schemePBKDF2 hashes each hardware address with PBKDF2 and HMAC-SHA-512. Its
	// hashes appear in a Fingerprint as hex after the prefix "2:".
	schemePBKDF2 uint8 = 2
)

// pbkdf2Iterations is the PBKDF2 work factor of schemePBKDF2.
const pbkdf2Iterations = 220_000

// fingerprintSalt separates these hashes from any other hash of a hardware address.
const fingerprintSalt = "synnax-license-fingerprint"

// activateURL is the Synnax portal page that issues a license key for a machine.
const activateURL = "https://portal.synnaxlabs.com/licenses/activate"

// readFingerprint hashes the hardware addresses of the machine's interfaces, skipping
// loopback and point-to-point interfaces and those without an address. The result is
// empty on a machine with no such interface. With fips, it holds only the hashes of
// schemePBKDF2.
func readFingerprint(fips bool) (Fingerprint, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	addrs := make([]string, 0, len(ifaces))
	for _, iface := range ifaces {
		if iface.Flags&net.FlagLoopback != 0 ||
			iface.Flags&net.FlagPointToPoint != 0 ||
			len(iface.HardwareAddr) == 0 {
			continue
		}
		addrs = append(addrs, iface.HardwareAddr.String())
	}
	slices.Sort(addrs)
	return hashAddresses(slices.Compact(addrs), fips)
}

// hashAddresses returns the fingerprint of the given hardware addresses: their hashes
// under the first scheme, then under the second, both in the order of addrs. The
// portal pairs the two schemes of an adapter by this order. Both schemes make
// recovering an address from its hash slow, since the space of addresses is small. With
// fips, the first scheme does not run, since NIST does not approve Argon2id.
func hashAddresses(addrs []string, fips bool) (Fingerprint, error) {
	var (
		wg      sync.WaitGroup
		argon   []string
		derived = make([]string, len(addrs))
		errs    = make([]error, len(addrs))
	)
	for i, addr := range addrs {
		if !fips {
			argon = append(argon, hex.EncodeToString(argon2.IDKey(
				[]byte(addr),
				[]byte(fingerprintSalt),
				1,
				4*1024,
				1,
				32,
			)))
		}
		wg.Go(func() {
			sum, err := pbkdf2.Key(
				sha512.New,
				addr,
				[]byte(fingerprintSalt),
				pbkdf2Iterations,
				32,
			)
			derived[i], errs[i] = token(schemePBKDF2, hex.EncodeToString(sum)), err
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return slices.Concat(argon, derived), nil
}

// token is how a hash of the given scheme appears in a Fingerprint.
func token(scheme uint8, hash string) string {
	if scheme == schemeArgon2id {
		return hash
	}
	return strconv.Itoa(int(scheme)) + ":" + hash
}

// Covers reports whether a license bound to the given hashes applies to this machine:
// an unbound license always does, and a bound one does when any hash belongs to the
// fingerprint under the given scheme. Hashes from a scheme this Core does not
// implement never match.
func (f Fingerprint) Covers(scheme uint8, hashes []string) bool {
	if len(hashes) == 0 {
		return true
	}
	if scheme != schemeArgon2id && scheme != schemePBKDF2 {
		return false
	}
	for _, hash := range hashes {
		if slices.Contains(f, token(scheme, hash)) {
			return true
		}
	}
	return false
}

// ActivationURL returns the portal page that activates the machine with this
// fingerprint, suggesting name as the machine's name when name is not empty.
func (f Fingerprint) ActivationURL(name string) string {
	q := url.Values{"fingerprint": {strings.Join(f, ",")}}
	if name != "" {
		q.Set("name", name)
	}
	return activateURL + "?" + q.Encode()
}

// FIPSApproved reports whether FIPS mode accepts l: a license bound with Argon2id
// fingerprints is refused, and an unbound one is accepted.
func (l License) FIPSApproved() bool {
	return len(l.Fingerprints) == 0 || l.FingerprintScheme != schemeArgon2id
}
