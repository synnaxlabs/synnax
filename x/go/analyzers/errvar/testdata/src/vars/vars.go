// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package vars

import "errors"

type custom struct{}

func (*custom) Error() string { return "custom" }

var NotFound = errors.New("not found") // want "error variable NotFound must start with Err"

var closed = errors.New("closed") // want "error variable closed must start with err"

var (
	ErrA    = errors.New("a")
	errB    = errors.New("b")
	Invalid error                            // want "error variable Invalid must start with Err"
	wrapped = func() error { return ErrA }() // want "error variable wrapped must start with err"
	_       = errors.New("blank")
)

var x, y error = ErrA, errB // want "error variable x must start with err" "error variable y must start with err"

var (
	Custom  = &custom{}
	Message = "not an error"
)

func Local() error {
	local := errors.New("local")
	var other error = local
	return other
}
