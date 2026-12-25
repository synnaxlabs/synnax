// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package launch

import (
	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// UpdateArgs returns the arguments of the `synnax` command that updates the Core to
// version to for a client of the Core. With whenIdle, the update waits until nothing
// records. It returns an error that wraps validate.ErrValidation, and does not repeat
// to, when to is not a version. So no other text, such as a flag, reaches the command.
func UpdateArgs(to string, whenIdle bool) ([]string, error) {
	if !version.Valid(to) {
		return nil, errors.Mark(
			errors.New("the version is not one of a release"),
			validate.ErrValidation,
		)
	}
	args := []string{"update", to, "--detached"}
	if whenIdle {
		args = append(args, "--when-idle")
	}
	return args, nil
}
