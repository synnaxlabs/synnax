// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Command verify checks release files against the signature files next to them, with
// the
// release public keys:
//
//	go run ./cmd/release/verify -version 0.63.0 synnax-v0.63.0-linux
package main

import (
	"fmt"
	"os"

	"github.com/synnaxlabs/synnax/cmd/release"
	pkgrelease "github.com/synnaxlabs/synnax/pkg/release"
)

func main() {
	if err := release.Verify(
		os.Args[1:],
		pkgrelease.DefaultConfig,
		os.Stdout,
		os.Stderr,
	); err != nil {
		if _, printErr := fmt.Fprintln(os.Stderr, err); printErr != nil {
			os.Exit(2)
		}
		os.Exit(1)
	}
}
