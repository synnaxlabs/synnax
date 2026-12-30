// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package folder

import (
	"uuid"

	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// ResourceID returns the resource ID of the folder with key.
func ResourceID(key Key) resource.ID {
	return resource.ID{Type: resource.TypeArcFolder, Key: key.String()}
}

// KeyFromResourceID returns the folder key in id, or a validation error.
func KeyFromResourceID(id resource.ID) (Key, error) {
	if id.Type != resource.TypeArcFolder {
		return uuid.Nil(), errors.Wrapf(
			validate.ErrValidation, "must be an Arc folder, got %q", id.Type,
		)
	}
	key, err := uuid.Parse(id.Key)
	if err != nil {
		return uuid.Nil(), errors.Wrapf(
			validate.ErrValidation, "invalid Arc folder key %q: %v", id.Key, err,
		)
	}
	return key, nil
}
