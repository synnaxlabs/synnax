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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/storage"
	versiontest "github.com/synnaxlabs/synnax/pkg/version/testutil"
)

var _ = Describe("Installation", func() {
	var (
		inst installation.Installation
		dir  string
	)
	BeforeEach(func() {
		root := GinkgoT().TempDir()
		// Windows runs no file whose name has no extension.
		inst.Binary = filepath.Join(root, "synnax.exe")
		dir = filepath.Join(root, "state")
	})

	Describe("Old", func() {
		It("Should name a file beside the binary", func() {
			Expect(inst.Old()).To(Equal(inst.Binary + ".old"))
		})
	})

	Describe("New", func() {
		It("Should name a file beside the binary", func() {
			Expect(inst.New()).To(Equal(inst.Binary + ".new"))
		})
	})

	Describe("Waiting", func() {
		It("Should name a file beside the binary", func() {
			Expect(inst.Waiting()).To(Equal(inst.Binary + ".waiting"))
		})
	})

	Describe("OldVersion", func() {
		It("Should return the version of the binary that the update replaced", func(
			ctx SpecContext,
		) {
			versiontest.WriteBinary(inst.Old(), "0.62.1")
			Expect(inst.OldVersion(ctx)).To(Equal("0.62.1"))
		})

		It("Should return no version when there is no such binary", func(
			ctx SpecContext,
		) {
			Expect(inst.OldVersion(ctx)).To(BeEmpty())
		})

		It("Should fail when the binary does not run", func(ctx SpecContext) {
			Expect(os.WriteFile(inst.Old(), []byte("broken"), 0o755)).To(Succeed())
			Expect(inst.OldVersion(ctx)).Error().
				To(MatchError(HavePrefix("failed to run ")))
		})
	})

	Describe("OldFor", func() {
		BeforeEach(func() { versiontest.WriteBinary(inst.Binary, "0.63.0") })

		DescribeTable("Should return the version of a binary that fits the backup",
			func(ctx SpecContext, old, backup, want string) {
				versiontest.WriteBinary(inst.Old(), old)
				Expect(inst.OldFor(ctx, backup)).To(Equal(want))
			},
			Entry("the version of the backup", "0.62.1", "0.62.1", "0.62.1"),
			Entry("another version", "0.62.0", "0.62.1", ""),
			Entry("an older one, for a backup with no version",
				"0.60.0", storage.UnknownVersion, "0.60.0"),
			Entry("the installed one, for a backup with no version",
				"0.63.0", storage.UnknownVersion, ""),
			Entry("a newer one, for a backup with no version",
				"0.64.0", storage.UnknownVersion, ""),
		)

		It("Should return no version when there is no such binary", func(
			ctx SpecContext,
		) {
			Expect(inst.OldFor(ctx, "0.62.1")).To(BeEmpty())
			Expect(installation.Installation{}.OldFor(ctx, "0.62.1")).To(BeEmpty())
		})

		It("Should fail when the installed binary does not run", func(ctx SpecContext) {
			versiontest.WriteBinary(inst.Old(), "0.60.0")
			Expect(os.WriteFile(inst.Binary, []byte("broken"), 0o755)).To(Succeed())
			Expect(inst.OldFor(ctx, storage.UnknownVersion)).Error().
				To(MatchError(HavePrefix("failed to run ")))
		})
	})

	Describe("RemoveUpdate", func() {
		write := func(path string) {
			GinkgoHelper()
			Expect(os.WriteFile(path, nil, 0o600)).To(Succeed())
		}

		It("Should remove the update and the binary that waits", func() {
			Expect(installation.WriteUpdate(dir, installation.Update{
				Phase: installation.UpdatePhaseWaiting,
				Step:  installation.UpdateStepDownload,
			})).To(Succeed())
			write(inst.Waiting())
			Expect(inst.RemoveUpdate(dir)).To(Succeed())
			Expect(installation.ReadUpdate(dir)).To(BeNil())
			Expect(inst.Waiting()).ToNot(BeAnExistingFile())
		})

		It("Should keep the Core, and the one that an undo puts back", func() {
			write(inst.Binary)
			write(inst.Old())
			Expect(inst.RemoveUpdate(dir)).To(Succeed())
			Expect(inst.Binary).To(BeAnExistingFile())
			Expect(inst.Old()).To(BeAnExistingFile())
		})

		It("Should do nothing when there is no update", func() {
			Expect(inst.RemoveUpdate(dir)).To(Succeed())
		})

		It("Should keep the binary that waits when the update stays", func() {
			// No system removes a folder that is not empty.
			path := filepath.Join(dir, "update.json")
			Expect(os.MkdirAll(filepath.Join(path, "x"), 0o700)).To(Succeed())
			write(inst.Waiting())
			Expect(inst.RemoveUpdate(dir)).
				To(MatchError(HavePrefix("remove " + path + ": ")))
			Expect(inst.Waiting()).To(BeAnExistingFile())
		})

		It("Should fail when the binary that waits stays", func() {
			Expect(os.MkdirAll(filepath.Join(inst.Waiting(), "x"), 0o700)).To(Succeed())
			Expect(inst.RemoveUpdate(dir)).
				To(MatchError(HavePrefix("remove " + inst.Waiting() + ": ")))
		})
	})
})
