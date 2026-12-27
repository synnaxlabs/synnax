// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package errors

import (
	"errors"
	"fmt"
)

func New(msg string) error { return errors.New(msg) }

func Wrap(err error, msg string) error { return fmt.Errorf("%s: %w", msg, err) }

func Newf(format string, args ...any) error { return fmt.Errorf(format, args...) }

func Wrapf(err error, format string, args ...any) error {
	return fmt.Errorf(format+": %w", append(args, err)...)
}
