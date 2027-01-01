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
	"encoding/json/v2"
	"uuid"

	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/encoding/msgpack"
)

// DecodeImExEnvelope materializes env's body as a current-version Enumeration, keyless
// and named after the envelope. An unknown version is a path-scoped validation error.
func DecodeImExEnvelope(
	ctx context.Context,
	env imex.Envelope,
) (Enumeration, error) {
	body, err := env.Decode[msgpack.EncodedJSON]()
	if err != nil {
		return Enumeration{}, err
	}
	if err := imex.RequireFields(body, "an enumeration", "entries"); err != nil {
		return Enumeration{}, err
	}
	v, err := autoDecodeEnvelope(ctx, env)
	if err != nil {
		return Enumeration{}, err
	}
	v.Key, v.Name = uuid.Nil(), env.Name
	return v, nil
}

// DecodeBody decodes data, an Enumeration that the file of another record carries at
// version, as a current-version Enumeration with its key. An unknown version is a
// path-scoped validation error.
func DecodeBody(
	ctx context.Context,
	version imex.Version,
	data msgpack.EncodedJSON,
) (Enumeration, error) {
	encoded, err := json.Marshal(data)
	if err != nil {
		return Enumeration{}, err
	}
	var env imex.Envelope
	if err := imex.Codec.Decode(encoded, &env); err != nil {
		return Enumeration{}, err
	}
	env.Version, env.Type = version, string(resource.TypeEnumeration)
	return autoDecodeEnvelope(ctx, env)
}
