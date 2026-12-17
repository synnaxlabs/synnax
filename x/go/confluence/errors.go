// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package confluence

import "github.com/synnaxlabs/x/errors"

var errTargetNotFound = errors.New("[address] - not found")

// NewTargetNotFoundError returns an error indicating that the given target could not
// be located.
func NewTargetNotFoundError(target string) error {
	return errors.Wrapf(errTargetNotFound, "target %s not found", target)
}
