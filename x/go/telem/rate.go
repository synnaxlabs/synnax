// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package telem

import (
	"github.com/synnaxlabs/x/telem/versions"
	"github.com/synnaxlabs/x/validate"
)

const (
	// Kilohertz is a data rate of 1 kHz.
	Kilohertz Rate = versions.Kilohertz
	// Megahertz is a data rate of 1 MHz.
	Megahertz Rate = versions.Megahertz
	// MaxRate is the highest rate whose period is at least 1 ns. A higher rate rounds
	// its period down to zero.
	MaxRate = 1000 * Megahertz
)

// ValidateRate attaches an error for field to v when rate is above MaxRate, is
// negative, has a period longer than TimeSpanMax, or is zero when zeroAllowed is
// false. It returns true when it attaches an error.
func ValidateRate(
	v *validate.Validator,
	field string,
	rate Rate,
	zeroAllowed bool,
) bool {
	err := rateError(field, rate, zeroAllowed)
	v.Exec(func() error { return err })
	return err != nil
}

func rateError(field string, rate Rate, zeroAllowed bool) error {
	v := validate.New()
	if zeroAllowed {
		if v.GreaterThanEq(field, rate, 0) || rate == 0 {
			return v.Error()
		}
	} else if v.GreaterThan(field, rate, 0) {
		return v.Error()
	}
	if !v.LessThanEq(field, rate, MaxRate) {
		v.Ternaryf(
			field,
			float64(Second)/float64(rate) > float64(TimeSpanMax),
			"must have a period of at most %s",
			TimeSpanMax,
		)
	}
	return v.Error()
}
