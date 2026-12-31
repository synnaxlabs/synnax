// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package common holds the request translation steps that the gRPC handlers share.
package common

import (
	"strconv"

	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// Invalid returns err as a validation error at path.
func Invalid(err error, path ...string) error {
	return validate.PathedError(
		errors.Wrap(validate.ErrValidation, err.Error()),
		path...,
	)
}

// DecodeActions decodes each JSON action of raw. A failed decode is a validation error
// at the path of the action.
func DecodeActions[A any](raw [][]byte) ([]A, error) {
	actions := make([]A, len(raw))
	for i, b := range raw {
		if err := json.Codec.Decode(b, &actions[i]); err != nil {
			return nil, Invalid(err, "actions", strconv.Itoa(i))
		}
	}
	return actions, nil
}

// EncodeActions encodes each action as JSON.
func EncodeActions[A any](actions []A) ([][]byte, error) {
	raw := make([][]byte, len(actions))
	for i, a := range actions {
		var err error
		if raw[i], err = json.Codec.Encode(a); err != nil {
			return nil, err
		}
	}
	return raw, nil
}
