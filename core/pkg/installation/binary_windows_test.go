// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package installation_test

import (
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/installation"
	. "github.com/synnaxlabs/x/io/fs/testutil"
)

var _ = Describe("A binary that waits and that another program reads", func() {
	It("Should go with its update once the program closes it", func() {
		dir := GinkgoT().TempDir()
		inst := installation.Installation{Binary: filepath.Join(dir, "synnax.exe")}
		Expect(os.WriteFile(inst.Waiting(), nil, 0o600)).To(Succeed())
		time.AfterFunc(500*time.Millisecond, Hold(inst.Waiting()))
		Expect(inst.RemoveUpdate(filepath.Join(dir, "state"))).To(Succeed())
		Expect(inst.Waiting()).ToNot(BeAnExistingFile())
	})
})
