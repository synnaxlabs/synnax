// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package config

import (
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// Keep reports whether a check of a config goes on past err, the error of the part with
// key, instead of returning it. A nil Keep goes on past no error.
type Keep = func(key string, err error) bool

// Ratchet returns the Keep for the checks of an entry that replaces stored. It runs
// check on stored with a Keep that notes the key of each part that fails with a
// validation error, and goes on. The Keep it returns goes on past a validation error of
// a noted part, so a save keeps a break that the stored entry already had and refuses a
// new one. A part with an empty key matches no part of stored. Ratchet returns a nil
// Keep when stored is nil, and the error of check that is not a validation error. A
// validation error that check returns notes no more parts.
func Ratchet[E any](stored *E, check func(e *E, keep Keep) error) (Keep, error) {
	if stored == nil {
		return nil, nil
	}
	broken := make(set.Set[string])
	if err := check(stored, func(key string, err error) bool {
		if !errors.Is(err, validate.ErrValidation) {
			return false
		}
		if key != "" {
			broken.Add(key)
		}
		return true
	}); err != nil && !errors.Is(err, validate.ErrValidation) {
		return nil, err
	}
	return func(key string, err error) bool {
		return key != "" && errors.Is(err, validate.ErrValidation) &&
			broken.Contains(key)
	}, nil
}
