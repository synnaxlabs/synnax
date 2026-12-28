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

	v2 "github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy/versions/v2"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/x/encoding/msgpack"
)

// Latest is the version stamped on exported policies and the only version that an
// import accepts. Oracle cannot write it: it refuses to mark a type that reaches an
// enum with a removed member, as an older file could hold that member. No file of a
// policy is older than the removal.
const Latest imex.Version = 2

// Definition names the generated JSON Schema of Policy.
const Definition = "policy.Policy"

// DecodeImExEnvelope materializes env's body as a current-version Policy, keyless and
// named after the envelope. An unknown version is a path-scoped validation error, and
// so is a file with no objects or no actions, which would take access away.
func DecodeImExEnvelope(_ context.Context, env imex.Envelope) (Policy, error) {
	if env.Version != Latest {
		return Policy{}, imex.NewErrUnsupportedVersion(env.Type, env.Version, Latest)
	}
	body, err := env.Decode[msgpack.EncodedJSON]()
	if err != nil {
		return Policy{}, err
	}
	if err := imex.RequireFields(body, "a policy", "objects", "actions"); err != nil {
		return Policy{}, err
	}
	p, err := env.Decode[v2.Policy]()
	if err != nil {
		return Policy{}, err
	}
	p.Key, p.Name = uuid.Nil(), env.Name
	return p, nil
}
