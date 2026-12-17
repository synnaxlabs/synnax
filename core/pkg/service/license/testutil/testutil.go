// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil signs license keys for specs that verify them.
package testutil

import (
	"crypto/mldsa"
	"encoding/base64"
	"encoding/json"

	"github.com/synnaxlabs/synnax/pkg/service/license"
)

// Sign returns a license key carrying lic, signed with priv under the key id kid. The
// header names the parameter set of priv as its algorithm.
func Sign(priv *mldsa.PrivateKey, kid string, lic license.License) (string, error) {
	h, err := json.Marshal(struct {
		Alg string `json:"alg"`
		Typ string `json:"typ"`
		Kid string `json:"kid"`
	}{Alg: priv.PublicKey().Parameters().String(), Typ: "JWT", Kid: kid})
	if err != nil {
		return "", err
	}
	payload, err := json.Marshal(lic)
	if err != nil {
		return "", err
	}
	enc := base64.RawURLEncoding
	input := enc.EncodeToString(h) + "." + enc.EncodeToString(payload)
	sig, err := priv.Sign(nil, []byte(input), nil)
	if err != nil {
		return "", err
	}
	return input + "." + enc.EncodeToString(sig), nil
}
