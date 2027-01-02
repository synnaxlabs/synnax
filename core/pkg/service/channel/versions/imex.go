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

	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/x/encoding/msgpack"
)

// unitField is the field of a file that holds the text of the unit of new samples. A
// stored channel holds a number there, which means nothing in another Core.
const unitField = "unit"

// DecodeImExEnvelope materializes env's body as a current-version Channel with the name
// of the envelope, and no key, group, or project. The unit of the file is the one entry
// of Units, at key 0, as in a new channel. An unknown version is a path-scoped
// validation error.
func DecodeImExEnvelope(ctx context.Context, env imex.Envelope) (Channel, error) {
	body, err := env.Decode[msgpack.EncodedJSON]()
	if err != nil {
		return Channel{}, err
	}
	if err := imex.RequireFields(body, "a channel", "data_type"); err != nil {
		return Channel{}, err
	}
	file, err := env.Decode[struct {
		Unit string `json:"unit"`
	}]()
	if err != nil {
		return Channel{}, err
	}
	if env, err = env.WithoutFields(unitField); err != nil {
		return Channel{}, err
	}
	c, err := autoDecodeEnvelope(ctx, env)
	if err != nil {
		return Channel{}, err
	}
	c.RawKey, c.Name, c.Group, c.Project = 0, env.Name, nil, nil
	c.Unit, c.Units = 0, nil
	if file.Unit != "" {
		c.Units = map[UnitKey]string{c.Unit: file.Unit}
	}
	return c, nil
}
