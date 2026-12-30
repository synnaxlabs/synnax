// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package codesign

import (
	"context"
	"os/exec"
	"strings"

	"github.com/synnaxlabs/x/errors"
)

// requirement holds for a Developer ID signature of the team of Synnax. Apple issues
// the certificate and its root, so it does not depend on the certificates that a user
// trusts. The two fields mark the Developer ID authority and a certificate of it for
// programs.
const requirement = `=anchor apple generic` +
	` and certificate 1[field.1.2.840.113635.100.6.2.6] exists` +
	` and certificate leaf[field.1.2.840.113635.100.6.1.13] exists` +
	` and certificate leaf[subject.OU] = "SHAF7B5BD6"`

func check(ctx context.Context, path string) error {
	out, err := exec.CommandContext(
		ctx,
		"/usr/bin/codesign",
		"--verify",
		"--strict",
		"-R", requirement,
		path,
	).CombinedOutput()
	if exit, ok := errors.AsType[*exec.ExitError](err); ok && exit.Exited() {
		first, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
		return errors.New(strings.TrimPrefix(first, path+": "))
	}
	return errors.Wrap(err, "failed to check the signature")
}
