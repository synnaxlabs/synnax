// Copyright 2027 Synnax Labs, Inc.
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
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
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

// ParseKeys parses each key of keys as a UUID. A failed parse is a validation error at
// the path of keys.
func ParseKeys(keys []string) ([]uuid.UUID, error) {
	parsed, err := lo.MapErr(keys, func(k string, _ int) (uuid.UUID, error) {
		return uuid.Parse(k)
	})
	if err != nil {
		return nil, Invalid(err, "keys")
	}
	return parsed, nil
}

// DecodeDispatch returns the dispatch of the JSON actions raw to the record with key.
// A key that is not a UUID or a failed decode is a validation error.
func DecodeDispatch[A any](
	key, dispatchKey string,
	raw [][]byte,
) (actions.DispatchRequest[uuid.UUID, A], error) {
	parsed, err := uuid.Parse(key)
	if err != nil {
		return actions.DispatchRequest[uuid.UUID, A]{}, Invalid(err, "key")
	}
	acts, err := DecodeActions[A](raw)
	if err != nil {
		return actions.DispatchRequest[uuid.UUID, A]{}, err
	}
	return actions.DispatchRequest[uuid.UUID, A]{
		Key:         parsed,
		DispatchKey: dispatchKey,
		Actions:     acts,
	}, nil
}
