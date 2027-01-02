// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build darwin || windows

package fs_test

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// beRefused matches an error of ClaimDir that a person can act on and that contains
// each of texts.
func beRefused(texts ...string) OmegaMatcher {
	matchers := make([]OmegaMatcher, 0, len(texts)+1)
	matchers = append(matchers, MatchError(func(err error) bool {
		return errors.Is(err, validate.ErrValidation)
	}, "a validation error"))
	for _, text := range texts {
		matchers = append(matchers, MatchError(ContainSubstring(text)))
	}
	return SatisfyAll(matchers...)
}

var _ = Describe("ClaimDir", func() {
	var above string
	BeforeEach(func() {
		above = MustSucceed(filepath.EvalSymlinks(GinkgoT().TempDir()))
	})
	It("Should make a folder that does not exist", func() {
		path := filepath.Join(above, "Synnax Core")
		Expect(xfs.ClaimDir(path)).To(Equal(path))
		Expect(path).To(BeADirectory())
	})

	It("Should take an empty folder", func() {
		path := filepath.Join(above, "data")
		Expect(os.Mkdir(path, 0o755)).To(Succeed())
		Expect(xfs.ClaimDir(path)).To(Equal(path))
		Expect(os.ReadDir(path)).To(BeEmpty())
	})

	It("Should take a folder that holds only the file of Finder", func() {
		path := filepath.Join(above, "data")
		Expect(os.Mkdir(path, 0o755)).To(Succeed())
		Expect(os.WriteFile(
			filepath.Join(path, ".DS_Store"), []byte("view"), xfs.UserRW,
		)).To(Succeed())
		Expect(xfs.ClaimDir(path)).To(Equal(path))
		Expect(os.ReadDir(path)).To(BeEmpty())
	})

	It("Should return the path with no links in it", func() {
		target := filepath.Join(above, "target")
		Expect(os.Mkdir(target, 0o755)).To(Succeed())
		link := filepath.Join(above, "link")
		Expect(os.Symlink(target, link)).To(Succeed())
		Expect(xfs.ClaimDir(filepath.Join(link, "data"))).
			To(Equal(filepath.Join(target, "data")))
	})

	It("Should refuse a path that is not absolute", func() {
		Expect(xfs.ClaimDir(filepath.Join("some", "data"))).Error().
			To(beRefused("is not the full path of a folder"))
	})

	It("Should refuse a whole disk", func() {
		root := filepath.VolumeName(above) + string(filepath.Separator)
		Expect(xfs.ClaimDir(root)).Error().To(beRefused("is a whole disk"))
	})

	It("Should refuse a folder that holds something, and keep it", func() {
		path := filepath.Join(above, "data")
		file := filepath.Join(path, "notes.txt")
		Expect(os.Mkdir(path, 0o755)).To(Succeed())
		Expect(os.WriteFile(file, []byte("notes"), xfs.UserRW)).To(Succeed())
		Expect(xfs.ClaimDir(path)).Error().To(beRefused("is not empty"))
		Expect(file).To(BeAnExistingFile())
	})

	It("Should refuse a file", func() {
		path := filepath.Join(above, "data")
		Expect(os.WriteFile(path, []byte("notes"), xfs.UserRW)).To(Succeed())
		Expect(xfs.ClaimDir(path)).Error().To(beRefused("is not a folder"))
	})

	It("Should refuse a link", func() {
		target := filepath.Join(above, "target")
		Expect(os.Mkdir(target, 0o755)).To(Succeed())
		link := filepath.Join(above, "link")
		Expect(os.Symlink(target, link)).To(Succeed())
		Expect(xfs.ClaimDir(link)).Error().To(beRefused("is not a folder"))
	})

	It("Should return an error when the folder above does not exist", func() {
		path := filepath.Join(above, "missing", "data")
		Expect(xfs.ClaimDir(path)).Error().To(MatchError(os.ErrNotExist))
		Expect(filepath.Dir(path)).ToNot(BeAnExistingFile())
	})
})
