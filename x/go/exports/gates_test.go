// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package exports_test

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/exports"
	. "github.com/synnaxlabs/x/testutil"
)

func writeFile(path, content string) {
	GinkgoHelper()
	Expect(os.MkdirAll(filepath.Dir(path), 0o755)).To(Succeed())
	Expect(os.WriteFile(path, []byte(content), 0o644)).To(Succeed())
}

var _ = Describe("ReadGates", func() {
	It("Should read the gated modules and usages and the kept entries", func() {
		path := filepath.Join(GinkgoT().TempDir(), "gates.json")
		writeFile(path, `{
			"gated": [{"module": "core", "usage": "unused"}],
			"kept": [{"module": "x/go", "package": "p", "name": "A", "caller": "lint"}]
		}`)
		Expect(MustSucceed(exports.ReadGates(path))).To(Equal(exports.Gates{
			Gated: []exports.Gate{{Module: "core", Usage: "unused"}},
			Kept: []exports.Pending{
				{Module: "x/go", Package: "p", Name: "A", Caller: "lint"},
			},
		}))
	})

	It("Should reject a pending list in the gates file", func() {
		path := filepath.Join(GinkgoT().TempDir(), "gates.json")
		writeFile(path, `{"gated": [], "pending": []}`)
		Expect(exports.ReadGates(path)).Error().To(MatchError(ContainSubstring(
			`unknown field "pending"`,
		)))
	})
})

var _ = Describe("ReadPending", func() {
	It("Should join the entries of every file in the folder", func() {
		dir := GinkgoT().TempDir()
		writeFile(filepath.Join(dir, "sy-1-a.json"), `[
			{"module": "core", "package": "p", "name": "A", "caller": "sy-1-a"}
		]`)
		writeFile(filepath.Join(dir, "sy-2-b.json"), `[
			{"module": "x/go", "package": "q", "receiver": "T", "name": "B",
			 "caller": "sy-2-b"}
		]`)
		Expect(MustSucceed(exports.ReadPending(dir))).To(ConsistOf(
			exports.Pending{Module: "core", Package: "p", Name: "A", Caller: "sy-1-a"},
			exports.Pending{
				Module:   "x/go",
				Package:  "q",
				Receiver: "T",
				Name:     "B",
				Caller:   "sy-2-b",
			},
		))
	})

	It("Should read no entries from a missing folder", func() {
		dir := filepath.Join(GinkgoT().TempDir(), "missing")
		Expect(MustSucceed(exports.ReadPending(dir))).To(BeEmpty())
	})

	It("Should reject an entry with an unknown key", func() {
		dir := GinkgoT().TempDir()
		writeFile(filepath.Join(dir, "sy-1-a.json"), `[{"module": "core", "nme": "A"}]`)
		Expect(exports.ReadPending(dir)).Error().To(MatchError(ContainSubstring(
			`unknown field "nme"`,
		)))
	})

	It("Should reject a subfolder", func() {
		dir := GinkgoT().TempDir()
		writeFile(filepath.Join(dir, "user", "sy-1-a.json"), `[]`)
		Expect(exports.ReadPending(dir)).Error().To(MatchError(ContainSubstring(
			"not a JSON file",
		)))
	})

	It("Should reject a file that is not JSON", func() {
		dir := GinkgoT().TempDir()
		writeFile(filepath.Join(dir, "sy-1-a.yaml"), "")
		Expect(exports.ReadPending(dir)).Error().To(MatchError(ContainSubstring(
			"not a JSON file",
		)))
	})
})
