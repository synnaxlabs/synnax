// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Command ginkgosuite prints each Go package whose test files hold Ginkgo specs but no
// RunSpecs call, and exits with status 1 when it finds any.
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
	flag.Parse()
	dirs := flag.Args()
	if len(dirs) == 0 {
		dirs = []string{"."}
	}
	var count int
	for _, dir := range dirs {
		findings, err := ginkgosuite.Check(dir)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		for _, f := range findings {
			if _, err := fmt.Fprintln(os.Stdout, f); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(2)
			}
		}
		count += len(findings)
	}
	if count > 0 {
		fmt.Fprintf(os.Stderr, "%d packages have Ginkgo specs but no suite\n", count)
		os.Exit(1)
	}
}
