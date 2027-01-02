// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package unit

import (
	"strings"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// errPullFirst is returned for a commit of a file that both the Core and Git changed
// after the last commit of its unit. A pull shows both changes.
var errPullFirst = errors.Wrap(validate.ErrValidation, pullFirst)

const (
	pullFirst     = "pull first"
	pullFirstType = "sy.validation.pull_first"
)

func encode(_ *errors.Codec, err error) (errors.Payload, bool) {
	if !errors.CheapIs(err, errPullFirst) {
		return errors.Payload{}, false
	}
	return errors.Payload{
		Type: pullFirstType,
		Data: errors.MessageWithout(err, validate.ErrValidation),
	}, true
}

func decode(_ *errors.Codec, p errors.Payload) (error, bool) {
	if p.Type != pullFirstType {
		return nil, false
	}
	return errors.Wrap(errPullFirst, strings.TrimSuffix(p.Data, ": "+pullFirst)), true
}

// ErrorProvider encodes and decodes the error of a commit that needs a pull first as
// sy.validation.pull_first. It must come before the validation provider, which would
// encode it as a plain validation error.
func ErrorProvider() errors.Provider {
	return errors.Provider{Encode: encode, Decode: decode}
}
