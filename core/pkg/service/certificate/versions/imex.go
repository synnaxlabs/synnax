// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package versions

import (
	"context"
	"uuid"

	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// DecodeImExEnvelope materializes env's body as a current-version Certificate, keyless
// and named after the envelope. An unknown version is a path-scoped validation error,
// and a file with no source, or with a private key, is a validation error.
func DecodeImExEnvelope(ctx context.Context, env imex.Envelope) (Certificate, error) {
	body, err := env.Decode[msgpack.EncodedJSON]()
	if err != nil {
		return Certificate{}, err
	}
	if _, ok := body["private_key_pem"]; ok {
		return Certificate{}, validate.PathedError(errors.Wrap(
			validate.ErrValidation,
			"a file cannot hold a private key: save it as a secret in the Core, and "+
				"name that secret in private_key",
		), "private_key_pem")
	}
	v, err := autoDecodeEnvelope(ctx, env)
	if err != nil {
		return Certificate{}, err
	}
	base := v.Base()
	base.Key, base.Name = uuid.Nil(), env.Name
	v.SetBase(base)
	return v, nil
}
