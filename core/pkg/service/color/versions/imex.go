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
)

// DecodeImExEnvelope materializes env's body as a current-version Named, keyless and
// named after the envelope. An unknown version is a path-scoped validation error.
func DecodeImExEnvelope(ctx context.Context, env imex.Envelope) (Named, error) {
	body, err := env.Decode[msgpack.EncodedJSON]()
	if err != nil {
		return Named{}, err
	}
	if err := imex.RequireFields(body, "a color", "light"); err != nil {
		return Named{}, err
	}
	v, err := autoDecodeEnvelope(ctx, env)
	if err != nil {
		return Named{}, err
	}
	v.Key, v.Name = uuid.Nil(), env.Name
	return v, nil
}
