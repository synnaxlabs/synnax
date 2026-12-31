// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cmd_test

import (
	"os"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd"
	"github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

// runMainEnv makes the test binary run cmd.RunMain instead of the specs.
const runMainEnv = "SYNNAX_CMD_TEST_RUN_MAIN"

// TestMain runs cmd.RunMain when runMainEnv is set, so a spec can run it in a child
// process with its own arguments and output.
func TestMain(m *testing.M) {
	if os.Getenv(runMainEnv) != "" {
		cmd.RunMain(start.Options{})
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestCmd(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Cmd Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()
