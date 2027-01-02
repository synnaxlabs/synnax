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

// DecodeImExEnvelope materializes env's body as a current-version Panel, keyless and
// named after the envelope. A version other than Latest is a path-scoped validation
// error, since no Core before Latest exports a panel alone. So is a file with no root,
// which would take away every tab.
func DecodeImExEnvelope(_ context.Context, env imex.Envelope) (Panel, error) {
	if env.Version != Latest {
		return Panel{}, imex.NewErrUnsupportedVersion(env.Type, env.Version, Latest)
	}
	body, err := env.Decode[msgpack.EncodedJSON]()
	if err != nil {
		return Panel{}, err
	}
	if err = imex.RequireFields(body, "a panel", "root"); err != nil {
		return Panel{}, err
	}
	p, err := env.Decode[Panel]()
	if err != nil {
		return Panel{}, err
	}
	p.Key, p.Name = uuid.Nil(), env.Name
	return p, nil
}
