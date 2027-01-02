// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package versions holds the stored formats of a text style, and the form of its file.
package versions

import (
	"context"
	"uuid"

	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/x/encoding/msgpack"
)

// DecodeImExEnvelope materializes env's body as a current-version Style, keyless and
// named after the envelope. An unknown version is a path-scoped validation error.
func DecodeImExEnvelope(ctx context.Context, env imex.Envelope) (Style, error) {
	body, err := env.Decode[msgpack.EncodedJSON]()
	if err != nil {
		return Style{}, err
	}
	if err := imex.RequireFields(body, "a text style", "size", "weight"); err != nil {
		return Style{}, err
	}
	s, err := autoDecodeEnvelope(ctx, env)
	if err != nil {
		return Style{}, err
	}
	s.Key, s.Name = uuid.Nil(), env.Name
	return s, nil
}
