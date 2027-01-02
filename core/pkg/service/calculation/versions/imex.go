// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package versions holds the stored formats of a calculation and decodes an exported
// one of any version into the current type.
package versions

import (
	"context"
	"uuid"

	channel "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v3"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/x/encoding/msgpack"
)

// DecodeImExEnvelope materializes env's body as a current-version Calculation with no
// key, output, reads, or units. An unknown version is a path-scoped validation error.
func DecodeImExEnvelope(ctx context.Context, env imex.Envelope) (Calculation, error) {
	body, err := env.Decode[msgpack.EncodedJSON]()
	if err != nil {
		return Calculation{}, err
	}
	if err := imex.RequireFields(
		body, "a calculation", "data_type", "expression",
	); err != nil {
		return Calculation{}, err
	}
	// A stored calculation holds the key of each unit, and the file its text.
	if env, err = env.WithoutFields(channel.UnitsField); err != nil {
		return Calculation{}, err
	}
	c, err := autoDecodeEnvelope(ctx, env)
	if err != nil {
		return Calculation{}, err
	}
	c.Key, c.Output, c.Reads, c.Status = uuid.Nil(), 0, nil, nil
	return c, nil
}

// DecodeUnits returns the units that the file env names, or nil when it has no list of
// units.
func DecodeUnits(env imex.Envelope) ([]channel.FileUnit, error) {
	file, err := env.Decode[struct {
		Units []channel.FileUnit `json:"units"`
	}]()
	return file.Units, err
}
