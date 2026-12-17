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
	v0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
)

// DecodeV0 decodes env as a v0 ICD when env holds a v0 file, and returns false for a
// newer file. The v0 shape holds the enum values that v1.InternStates moves into
// enumerations.
func DecodeV0(env imex.Envelope) (v0.ICD, bool, error) {
	if env.Version != v0.Version {
		return v0.ICD{}, false, nil
	}
	ic, err := env.Decode[v0.ICD]()
	if err != nil {
		return v0.ICD{}, false, err
	}
	return ic, true, nil
}
