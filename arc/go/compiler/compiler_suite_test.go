// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package compiler_test

import (
	"context"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/tetratelabs/wazero"
)

func TestCompiler(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Compiler Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

// compilationCache holds the code that the wazero runtimes of the specs share, so each
// runtime does not compile the host modules and runtime functions again.
var compilationCache wazero.CompilationCache

var _ = BeforeSuite(func() {
	ShouldNotLeakGoroutines()
	compilationCache = wazero.NewCompilationCache()
	DeferCleanup(compilationCache.Close)
})

func discardReport(context.Context, string, string) {}
