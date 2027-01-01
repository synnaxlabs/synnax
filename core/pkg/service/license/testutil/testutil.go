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

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/license"
)

// Sign returns a license key carrying lic, signed with priv under the key id kid. The
// header names the parameter set of priv as its algorithm. It panics if signing fails.
func Sign(priv *mldsa.PrivateKey, kid string, lic license.License) string {
	h := lo.Must(json.Marshal(struct {
		Alg string `json:"alg"`
		Typ string `json:"typ"`
		Kid string `json:"kid"`
	}{Alg: priv.PublicKey().Parameters().String(), Typ: "JWT", Kid: kid}))
	enc := base64.RawURLEncoding
	payload := lo.Must(json.Marshal(lic))
	input := enc.EncodeToString(h) + "." + enc.EncodeToString(payload)
	sig := lo.Must(priv.Sign(nil, []byte(input), nil))
	return input + "." + enc.EncodeToString(sig)
}
