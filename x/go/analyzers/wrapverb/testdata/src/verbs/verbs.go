// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package verbs

import (
	"fmt"

	"github.com/synnaxlabs/x/errors"
)

type custom struct{}

func (*custom) Error() string { return "custom" }

func Calls(err error, c *custom, s string, n int, format string, args []any) {
	_ = errors.Newf(
		"x: %v",
		err,
	) // want `error formatted with %v is not a cause`
	_ = errors.Newf(
		"x: %s",
		err,
	) // want `error formatted with %s is not a cause`
	_ = errors.Newf(
		"x: %+v",
		err,
	) // want `error formatted with %v is not a cause`
	_ = errors.Newf(
		"x: %v",
		c,
	) // want `error formatted with %v is not a cause`
	_ = errors.Newf(
		"%% %d %v",
		n,
		err,
	) // want `error formatted with %v is not a cause`
	_ = errors.Newf(
		"%*d %v",
		n,
		n,
		err,
	) // want `error formatted with %v is not a cause`
	_ = errors.Newf(
		"%.*d %v",
		n,
		n,
		err,
	) // want `error formatted with %v is not a cause`
	_ = errors.Newf(
		"%-10s %v",
		s,
		err,
	) // want `error formatted with %v is not a cause`
	_ = errors.Newf(
		"%[2]v %[1]s",
		s,
		err,
	) // want `error formatted with %v is not a cause`
	_ = errors.Newf(
		"%[2]d %v",
		n,
		err,
	) // want `error formatted with %d is not a cause`
	_ = errors.Newf(
		"%.[2]*d %v",
		n,
		n,
		n,
		err,
	) // want `error formatted with %v is not a cause`
	_ = errors.Newf("x: %w", err)
	_ = errors.Newf("type %T", err)
	_ = errors.Newf("pointer %p", c)
	_ = errors.Newf("%[x]v", err)
	_ = errors.Newf("%[1v", err)
	_ = errors.Newf("%.[x]d", err)
	_ = errors.Newf("x: %", err)
	_ = errors.Newf("x: %s", err.Error())
	_ = errors.Newf("%s %d", s, n)
	_ = errors.Newf("%%v %w", err)
	_ = errors.Newf("%[1]v %[1]w", err)
	_ = errors.Newf("%[3]v", err)
	_ = errors.Newf(format, err)
	_ = errors.Newf("x: %v", args...)
	_ = errors.Wrapf(err, "x: %v", s)
	_ = fmt.Errorf("x: %v", err)
}
