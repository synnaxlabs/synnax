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
	"crypto/tls"
	"slices"
	"strings"
)

// KeyExchange is a mode that sets the TLS key exchange groups a listener accepts, and
// in cnsa2 the TLS 1.3 cipher suite.
type KeyExchange string

const (
	// KeyExchangeAny accepts the default key exchange groups of the Go runtime.
	KeyExchangeAny KeyExchange = "any"
	// KeyExchangeHybrid accepts only ML-KEM groups: X25519MLKEM768, SecP256r1MLKEM768,
	// SecP384r1MLKEM1024, and MLKEM1024.
	KeyExchangeHybrid KeyExchange = "hybrid"
	// KeyExchangeCNSA2 accepts only the ML-KEM-1024 groups that CNSA 2.0 permits:
	// SecP384r1MLKEM1024 and MLKEM1024. It also limits every TLS 1.3 handshake of the
	// process, clients included, to TLS_AES_256_GCM_SHA384.
	KeyExchangeCNSA2 KeyExchange = "cnsa2"
)

// KeyExchangeModes is the text that lists each valid KeyExchange.
const KeyExchangeModes = "any, hybrid, or cnsa2"

// IsValid reports whether k is one of the defined KeyExchange values.
func (k KeyExchange) IsValid() bool {
	switch k {
	case KeyExchangeAny, KeyExchangeHybrid, KeyExchangeCNSA2:
		return true
	default:
		return false
	}
}

// groups returns the key exchange groups that k accepts, or nil when k leaves the
// groups to the Go runtime.
func (k KeyExchange) groups() []tls.CurveID {
	switch k {
	case KeyExchangeHybrid:
		return mlkemGroups
	case KeyExchangeCNSA2:
		return []tls.CurveID{tls.SecP384r1MLKEM1024, tls.MLKEM1024}
	case KeyExchangeAny:
		fallthrough
	default:
		return nil
	}
}

// mlkemGroups are the key exchange groups that use ML-KEM, alone or in a hybrid.
var mlkemGroups = []tls.CurveID{
	tls.X25519MLKEM768,
	tls.SecP256r1MLKEM768,
	tls.SecP384r1MLKEM1024,
	tls.MLKEM1024,
}

// isClassical reports whether g is a key exchange group without ML-KEM, which a
// quantum computer can break.
func isClassical(g tls.CurveID) bool { return !slices.Contains(mlkemGroups, g) }

// groupNames joins the names of groups with commas.
func groupNames(groups []tls.CurveID) string {
	names := make([]string, len(groups))
	for i, g := range groups {
		names[i] = g.String()
	}
	return strings.Join(names, ", ")
}
