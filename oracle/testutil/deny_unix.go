// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build unix

package testutil

import (
	"context"
	"os"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

func denyDirRead(_ context.Context, dir string) {
	ginkgo.GinkgoHelper()
	gomega.Expect(os.Chmod(dir, 0o000)).To(gomega.Succeed())
	ginkgo.DeferCleanup(func() {
		gomega.Expect(os.Chmod(dir, 0o755)).To(gomega.Succeed())
	})
}
