// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Command exports prints the exported Go identifiers that no other package uses and
// exits with status 1 when it finds any, 2 on an error, and 3 when it cannot print the
// error. With -base, it prints only the findings that the same module directories under
// the base checkout lack, and every finding of the modules and usages that the -gates
// file lists. -workspace adds modules that the checked modules depend on, without
// checking them.
//
//	go run ./cmd/exports [-goos linux] [-base dir] [-gates file] [-pending dir] \
//	  [-workspace a,b] <module dir>...
//
// The gates file holds {"gated": [{"module": "core", "usage": "unused"}, ...], "kept":
// [...]}, where usage is "unused" or "tests-only". Each JSON file in the -pending
// folder lists the identifiers whose first caller is in one open pull request:
// {"module", "package", "receiver" (for a method), "name", "caller" (the pull request's
// branch or URL)}. One file per caller keeps two pull requests with different callers
// from conflicting. Kept entries take the same form, for a caller that is not Go code
// and so never lands. With -base, the command drops their findings and fails on an
// entry of a checked module that matches no finding, so delete the file when its caller
// lands. The nightly "Check - Go exports" workflow passes none of these flags, so it
// still reports each such identifier, and it fails when a pending caller is no open
// branch or pull request.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/synnaxlabs/x/exports"
)

func main() {
	code, err := run()
	if err != nil {
		code = 2
		if _, printErr := fmt.Fprintln(os.Stderr, err); printErr != nil {
			code = 3
		}
	}
	os.Exit(code)
}

// run checks the modules that the flags select and returns the exit status.
func run() (int, error) {
	cfg, err := parseConfig()
	if err != nil {
		return 0, err
	}
	findings, err := exports.Check(context.Background(), cfg)
	if err != nil {
		return 0, err
	}
	summary := "%d exported identifiers no other package uses\n"
	if cfg.Base != "" {
		summary = "%d new or gated exported identifiers no other package uses\n"
	}
	wd, err := os.Getwd()
	if err != nil {
		return 0, err
	}
	for _, f := range findings {
		if rel, err := filepath.Rel(wd, f.Position.Filename); err == nil {
			f.Position.Filename = rel
		}
		if _, err := fmt.Fprintln(os.Stdout, f); err != nil {
			return 0, err
		}
	}
	if len(findings) == 0 {
		return 0, nil
	}
	if _, err := fmt.Fprintf(os.Stderr, summary, len(findings)); err != nil {
		return 0, err
	}
	return 1, nil
}

// parseConfig parses the flags into the configuration of the check.
func parseConfig() (exports.Config, error) {
	goos := flag.String(
		"goos", "darwin,linux,windows", "comma-separated GOOS values to load",
	)
	base := flag.String(
		"base", "", "checkout to compare with; print only the findings it lacks",
	)
	gates := flag.String("gates", "", "JSON file of the gated modules and usages")
	pending := flag.String(
		"pending", "", "folder of JSON files of identifiers whose caller is pending",
	)
	workspace := flag.String(
		"workspace", "", "comma-separated modules to add to the workspace",
	)
	flag.Parse()
	cfg := exports.Config{
		Modules: flag.Args(),
		GOOS:    strings.Split(*goos, ","),
		Base:    *base,
	}
	if *workspace != "" {
		cfg.Workspace = strings.Split(*workspace, ",")
	}
	if *gates != "" {
		g, err := exports.ReadGates(*gates)
		if err != nil {
			return exports.Config{}, err
		}
		cfg.Gated = g.Gated
		cfg.Pending = g.Kept
	}
	if *pending != "" {
		entries, err := exports.ReadPending(*pending)
		if err != nil {
			return exports.Config{}, err
		}
		cfg.Pending = append(cfg.Pending, entries...)
	}
	return cfg, nil
}
