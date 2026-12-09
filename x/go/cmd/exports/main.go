// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Command exports prints the exported Go identifiers that no other package uses and
// exits with status 1 when it finds any. With -base, it prints only the findings that
// the same module directories under the base checkout lack, and every finding of the
// modules and usages that the -gates file lists. -workspace adds modules that the
// checked modules depend on, without checking them.
//
//	go run ./cmd/exports [-goos linux] [-base dir] [-gates file] [-pending dir] \
//	  [-workspace a,b] <module dir>...
//
// The gates file holds {"gated": [{"module": "core", "usage": "unused"}, ...]}, where
// usage is "unused" or "tests-only". Each JSON file in the -pending folder lists the
// identifiers whose first caller is in one open pull request: {"module", "package",
// "receiver" (for a method), "name", "caller" (the pull request's branch or URL)}. One
// file per caller keeps two pull requests with different callers from conflicting.
// With -base, the command drops their findings and fails on an entry of a checked
// module that matches no finding, so delete the file when its caller lands. The
// nightly "Check - Go exports" workflow passes none of these flags, so it still
// reports each pending identifier.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/synnaxlabs/x/exports"
)

func main() {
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
		var file struct {
			Gated []exports.Gate `json:"gated"`
		}
		if err := decodeStrict(*gates, &file); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		cfg.Gated = file.Gated
	}
	if *pending != "" {
		entries, err := readPending(*pending)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		cfg.Pending = entries
	}
	findings, err := exports.Check(context.Background(), cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	summary := "%d exported identifiers no other package uses\n"
	if *base != "" {
		summary = "%d new or gated exported identifiers no other package uses\n"
	}
	wd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	for _, f := range findings {
		if rel, err := filepath.Rel(wd, f.Position.Filename); err == nil {
			f.Position.Filename = rel
		}
		fmt.Println(f)
	}
	if len(findings) > 0 {
		fmt.Fprintf(os.Stderr, summary, len(findings))
		os.Exit(1)
	}
}

// decodeStrict decodes the JSON file at path into v. A key that v lacks is an error, so
// a pending list left in the gates file fails.
func decodeStrict(path string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// readPending reads the entries of every JSON file in dir.
func readPending(dir string) ([]exports.Pending, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return nil, err
	}
	var all []exports.Pending
	for _, p := range paths {
		var entries []exports.Pending
		if err := decodeStrict(p, &entries); err != nil {
			return nil, err
		}
		all = append(all, entries...)
	}
	return all, nil
}
