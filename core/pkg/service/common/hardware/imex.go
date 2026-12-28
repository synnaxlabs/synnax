// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package hardware

import (
	"uuid"

	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// NewNotFoundError returns the validation error of an import with opts whose file names
// a device of type t that the project of opts does not hold, or Global when opts name
// no project. An import never makes such a device, because its file does not hold what
// a scan reads, such as the serial number.
func NewNotFoundError(name string, t resource.Type, opts imex.ImportOptions) error {
	place := "the project"
	if opts.Parent.IsZero() {
		place = "Global"
	}
	return validate.PathedError(errors.Wrapf(
		validate.ErrValidation,
		"no %s named %q is in %s: a scan must find the device first, and the device "+
			"must then be in %s with this name",
		resource.Noun(t),
		name,
		place,
		place,
	), "name")
}

// OwnersOf returns the rack and the project of a device that an import with opts makes.
// It returns a validation error on the rack field when opts names no rack.
func OwnersOf(opts imex.ImportOptions) (rack.Key, *project.Key, error) {
	if opts.Rack.IsZero() {
		return 0, nil, validate.PathedError(
			errors.Wrap(validate.ErrValidation, "pick the rack of the device"),
			"rack",
		)
	}
	r, err := rack.KeyFromResourceID(opts.Rack)
	if err != nil {
		return 0, nil, validate.PathedError(err, "rack")
	}
	p, err := project.SharedOwner(opts.Parent, opts.Tree)
	if err != nil {
		return 0, nil, err
	}
	return r, p, nil
}

// KeyBindings gives a key to each of bindings that has none: the key of the binding of
// stored with the same channel, or else a new one. It never gives a key that bindings
// already holds. fields returns the key and the channel of a binding.
func KeyBindings[B any](
	stored, bindings []B,
	fields func(*B) (key *string, ch channel.Key),
) {
	used := make(set.Set[string], len(bindings))
	for i := range bindings {
		key, _ := fields(&bindings[i])
		used.Add(*key)
	}
	byChannel := make(map[channel.Key]string, len(stored))
	for i := range stored {
		if key, ch := fields(&stored[i]); !used.Contains(*key) {
			byChannel[ch] = *key
		}
	}
	for i := range bindings {
		key, ch := fields(&bindings[i])
		if *key != "" {
			continue
		}
		if *key = byChannel[ch]; *key == "" {
			*key = uuid.New().String()
		}
		delete(byChannel, ch)
	}
}
