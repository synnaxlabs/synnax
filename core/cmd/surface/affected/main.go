// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Command affected prints the first file that differs between two checkouts of the
// repository and can change the build of the dump command, or nothing when no such file
// differs. When it prints nothing, the dumps of the two checkouts are the same.
//
//	go run ./cmd/surface/affected <base-dir> <head-dir>
package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/synnaxlabs/synnax/cmd/surface"
	"github.com/synnaxlabs/x/errors"
)

const dump = "core/cmd/surface/dump"

func main() {
	if err := run(context.Background()); err != nil {
		if _, printErr := fmt.Fprintln(os.Stderr, err); printErr != nil {
			os.Exit(2)
		}
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	if len(os.Args) != 3 {
		return errors.New("usage: affected <base-dir> <head-dir>")
	}
	base, head := os.Args[1], os.Args[2]
	commit, err := git(ctx, base, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	diff, err := git(
		ctx,
		head,
		"diff",
		"--name-only",
		"--no-renames",
		"-z",
		strings.TrimSpace(commit),
	)
	if err != nil {
		return err
	}
	changed := strings.Split(strings.TrimSuffix(diff, "\x00"), "\x00")
	file, err := surface.Affected(ctx, base, head, dump, changed)
	if err != nil {
		return err
	}
	if file != "" {
		_, err = fmt.Fprintln(os.Stdout, file)
	}
	return err
}

func git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return "", errors.Wrapf(err, "git %s in %s", strings.Join(args, " "), dir)
	}
	return string(out), nil
}
