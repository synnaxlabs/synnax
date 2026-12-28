// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package versions connects the format versions of a video view. It gives the Gorp
// migrations that upgrade stored video views, and it decodes imported video views of
// any version to the current format.
package versions

import (
	"context"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
)

// Migrations is the ordered migration chain for stored video views.
var Migrations []gorp.Migration

// DecodeImExEnvelope decodes the body of env as a current-version Video with no key and
// the name of env. An unknown version is a path-scoped validation error.
func DecodeImExEnvelope(ctx context.Context, env imex.Envelope) (Video, error) {
	v, err := autoDecodeEnvelope(ctx, env)
	if err != nil {
		return Video{}, err
	}
	v.Key = uuid.Nil()
	v.Name = env.Name
	return v, nil
}
