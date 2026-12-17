// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// A build with GOFIPS140 set turns FIPS mode on by default. This keeps the normal mode.
//
//go:debug fips140=off
package main

import (
	"github.com/synnaxlabs/synnax/cmd"
	"github.com/synnaxlabs/synnax/cmd/start"
)

func main() { cmd.RunMain(start.Options{}) }
