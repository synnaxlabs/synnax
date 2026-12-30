// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package labjack

import (
	"context"
	"strconv"
	"strings"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	v4 "github.com/synnaxlabs/synnax/pkg/service/labjack/versions/v4"
	"github.com/synnaxlabs/x/validate"
)

// modelOf returns the model of the device with key. ok is false when key is nil or the
// device does not exist.
func (s *Service) modelOf(
	ctx context.Context,
	snap gorp.Snapshot,
	key *device.Key,
) (model device.Model, ok bool, err error) {
	if key == nil {
		return "", false, nil
	}
	var found []device.Device
	if err = s.Devices.NewRetrieve().
		Where(device.MatchKeys(*key)).
		SkipMissingKeys().
		Entries(&found).
		Exec(ctx, snap); err != nil || len(found) == 0 {
		return "", false, err
	}
	return found[0].Model, true, nil
}

// models returns the v4.Models that reads devices through snap.
func (s *Service) models(snap gorp.Snapshot) v4.Models {
	return func(ctx context.Context, key device.Key) (device.Model, bool, error) {
		return s.modelOf(ctx, snap, &key)
	}
}

// validateRanges rejects an enabled analog channel whose range is above the largest
// range of model.
func validateRanges(model device.Model, c ReadConfig) error {
	ranges, ok := v4.Ranges[model]
	if !ok {
		return nil
	}
	limit := ranges[0]
	v := validate.New()
	for i, ch := range c.Channels {
		a, ok := ch.Variant.(AnalogReadChannel)
		if !ok || a.Disabled || a.Range <= limit {
			continue
		}
		v.Exec(func() error {
			return validate.PathedError(
				validate.Errorf(
					"%v V is above the largest range of a %s, %v V",
					a.Range,
					strings.ToUpper(string(model)),
					limit,
				),
				"channels", strconv.Itoa(i), "range",
			)
		})
	}
	return v.Error()
}
