// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Command sign signs a release file with the ML-DSA-87 release signing key:
//
//	go run ./cmd/release/sign -kid 1 -version 0.63.0 synnax-v0.63.0-linux
package main

import (
	"fmt"
	"os"

	"github.com/synnaxlabs/synnax/cmd/release"
)

func main() {
	if err := release.Run(
		os.Args[1:],
		os.Getenv,
		os.Stdin,
		os.Stdout,
		os.Stderr,
	); err != nil {
		if _, printErr := fmt.Fprintln(os.Stderr, err); printErr != nil {
			os.Exit(2)
		}
		os.Exit(1)
	}
}
