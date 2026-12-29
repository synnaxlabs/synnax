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
	"bytes"
	"context"
	"os/exec"
	"strings"
	"time"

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

// ResumeArgs returns the arguments of the `synnax` command that installs the update
// that waits. With whenIdle, the command does nothing while something records.
func ResumeArgs(whenIdle bool) []string {
	args := []string{"update", "resume"}
	if whenIdle {
		args = append(args, "--when-idle")
	}
	return args
}

// CancelUpdate removes the update that waits, with the command of binary that a person
// has for it. It returns the error that the command prints. The end of ctx does not end
// the command, because the client of the Core can leave at any time. CancelUpdate ends
// it after timeout.
func CancelUpdate(ctx context.Context, binary string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, binary, "update", "cancel")
	cmd.Stderr = &out
	err := cmd.Run()
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return errors.Newf("the cancel did not end within %s", timeout)
	}
	if text, ok := strings.CutPrefix(strings.TrimSpace(out.String()), "Error: "); ok {
		return errors.New(text)
	}
	return errors.Wrap(err, "failed to cancel the update")
}
