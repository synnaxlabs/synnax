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

// DecodeImExEnvelope materializes env's body as a current-version Secret, keyless and
// named after the envelope. An unknown version is a path-scoped validation error, and a
// file with no source, or with a value, is a validation error.
func DecodeImExEnvelope(ctx context.Context, env imex.Envelope) (Secret, error) {
	body, err := env.Decode[msgpack.EncodedJSON]()
	if err != nil {
		return Secret{}, err
	}
	if _, ok := body["value"]; ok {
		return Secret{}, validate.PathedError(errors.Wrap(
			validate.ErrValidation,
			"a file cannot hold the value of a secret: remove it, and set the value "+
				"in the Core",
		), "value")
	}
	v, err := autoDecodeEnvelope(ctx, env)
	if err != nil {
		return Secret{}, err
	}
	base := v.Base()
	base.Key, base.Name = uuid.Nil(), env.Name
	v.SetBase(base)
	return v, nil
}
