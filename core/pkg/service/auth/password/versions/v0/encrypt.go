// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v0

import (
	"context"
	"crypto/cipher"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
)

// NewEncrypt returns the migration that encrypts each stored hash with aead, under the
// key of its password as the associated data.
func NewEncrypt(aead cipher.AEAD) gorp.Migration {
	return migrate.NewEntry[Key, Key, Password, Password](
		"v0.encrypt_hashes",
		func(_ context.Context, p Password) (Password, error) {
			p.Hash = aead.Seal(nil, nil, p.Hash, p.Key[:])
			return p, nil
		},
	)
}
