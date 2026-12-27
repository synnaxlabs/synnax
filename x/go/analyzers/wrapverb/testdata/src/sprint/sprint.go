// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package sprint

import (
	"fmt"
	f "fmt"

	"github.com/synnaxlabs/x/errors"
	xerrors "github.com/synnaxlabs/x/errors"
)

func Sprintf(format string, args ...any) string { return fmt.Sprintf(format, args...) }

func Calls(err error, s string, n int, format string, args []any) {
	_ = errors.Wrap(err, fmt.Sprintf("user %s exists", s))   // want `errors.Wrap with fmt.Sprintf; use errors.Wrapf`
	_ = errors.New(fmt.Sprintf("user %s has %d keys", s, n)) // want `errors.New with fmt.Sprintf; use errors.Newf`
	_ = errors.New(fmt.Sprintf(format, args...))             // want `errors.New with fmt.Sprintf; use errors.Newf`
	_ = errors.Wrap(err, fmt.Sprintf("100%%"))               // want `errors.Wrap with fmt.Sprintf; use errors.Wrapf`
	_ = errors.New(fmt.Sprintf("x: %v", err))                // want `errors.New with fmt.Sprintf; use errors.Newf`
	_ = errors.Wrap(err, (fmt.Sprintf("user %s", s)))        // want `errors.Wrap with fmt.Sprintf; use errors.Wrapf`
	_ = (errors.Wrap)(err, fmt.Sprintf("user %s", s))        // want `errors.Wrap with fmt.Sprintf; use errors.Wrapf`
	_ = xerrors.Wrap(err, f.Sprintf("user %s", s))           // want `errors.Wrap with fmt.Sprintf; use errors.Wrapf`
	_ = errors.Wrap(err, fmt.Sprint(n))                      // want `errors.Wrap with fmt.Sprint; use errors.Wrapf`
	_ = xerrors.New(f.Sprint(s))                             // want `errors.New with fmt.Sprint; use errors.Newf`
	_ = errors.New(fmt.Sprint(s, n))                         // want `errors.New with fmt.Sprint; use errors.Newf`
	_ = errors.New(fmt.Sprint(args...))                      // want `errors.New with fmt.Sprint; use errors.Newf`
	_ = errors.New(fmt.Sprint())                             // want `errors.New with fmt.Sprint; use errors.Newf`
	_ = errors.Wrap(err, s)
	_ = errors.New(fmt.Sprintln(s))
	_ = errors.New(Sprintf("user %s", s))
	_ = errors.Wrapf(err, "user %s", s)
	_ = errors.Newf("user %s", s)
}
