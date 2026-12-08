// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package telem_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap"
)

var _ = BeforeSuite(func() {
	ShouldNotLeakGoroutines()
	zap.ReplaceGlobals(MustSucceed(zap.NewDevelopment()))
})

func TestTelem(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Telem Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()
