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

// DecodeImExEnvelope materializes env's body as a current-version Channel with the name
// of the envelope, and no key, group, or project. An unknown version is a path-scoped
// validation error.
func DecodeImExEnvelope(ctx context.Context, env imex.Envelope) (Channel, error) {
	body, err := env.Decode[msgpack.EncodedJSON]()
	if err != nil {
		return Channel{}, err
	}
	if err := imex.RequireFields(body, "a channel", "data_type"); err != nil {
		return Channel{}, err
	}
	c, err := autoDecodeEnvelope(ctx, env)
	if err != nil {
		return Channel{}, err
	}
	c.RawKey, c.Name, c.Group, c.Project = 0, env.Name, nil, nil
	return c, nil
}
