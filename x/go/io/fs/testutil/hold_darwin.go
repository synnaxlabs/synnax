// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"sync"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"golang.org/x/sys/unix"
)

// Hold keeps each program from moving or removing the file or folder at path, and from
// changing what a folder holds, until release or the end of the spec.
func Hold(path string) (release func()) {
	ginkgo.GinkgoHelper()
	var before unix.Stat_t
	gomega.Expect(unix.Stat(path, &before)).To(gomega.Succeed())
	flags := int(before.Flags)
	gomega.Expect(unix.Chflags(path, flags|unix.UF_IMMUTABLE)).To(gomega.Succeed())
	release = sync.OnceFunc(func() {
		gomega.Expect(unix.Chflags(path, flags)).To(gomega.Succeed())
	})
	ginkgo.DeferCleanup(release)
	return release
}
