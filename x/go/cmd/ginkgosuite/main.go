// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Command ginkgosuite prints each Go package whose test files hold Ginkgo specs but no
// RunSpecs call. It exits with status 1 when it finds any, 2 on an error, and 3 when it
// cannot print the error.
//
//	go run ./cmd/ginkgosuite <dir>...
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/synnaxlabs/x/ginkgosuite"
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

// run checks the directories that the arguments name and returns the exit status.
func run() (int, error) {
	flag.Parse()
	dirs := flag.Args()
	if len(dirs) == 0 {
		dirs = []string{"."}
	}
	var count int
	for _, dir := range dirs {
		findings, err := ginkgosuite.Check(dir)
		if err != nil {
			return 0, err
		}
		for _, f := range findings {
			if _, err := fmt.Fprintln(os.Stdout, f); err != nil {
				return 0, err
			}
		}
		count += len(findings)
	}
	if count == 0 {
		return 0, nil
	}
	const summary = "%d packages have Ginkgo specs but no suite\n"
	if _, err := fmt.Fprintf(os.Stderr, summary, count); err != nil {
		return 0, err
	}
	return 1, nil
}
