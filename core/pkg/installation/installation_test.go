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
)

var _ = Describe("Installation", func() {
	var (
		inst installation.Installation
		dir  string
	)
	BeforeEach(func() {
		root := GinkgoT().TempDir()
		inst.Binary = filepath.Join(root, "synnax")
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
