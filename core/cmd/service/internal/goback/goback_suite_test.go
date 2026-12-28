// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows || darwin

package goback_test

import (
	"os"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	versiontest "github.com/synnaxlabs/synnax/pkg/version/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

func TestMain(m *testing.M) {
	versiontest.RunBinary()
	os.Exit(m.Run())
}

func TestGoback(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Goback Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()
