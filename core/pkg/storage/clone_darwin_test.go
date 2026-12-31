// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package storage_test

import (
	"io/fs"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/storage"
	. "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
	"golang.org/x/sys/unix"
)

var _ = Describe("Clone", func() {
	var from, to string
	BeforeEach(func() {
		from = GinkgoT().TempDir()
		to = filepath.Join(GinkgoT().TempDir(), "data")
		Expect(os.WriteFile(filepath.Join(from, "LOCK"), nil, 0o600)).To(Succeed())
	})

	It("Should copy the data for its user only", func(ctx SpecContext) {
		WriteSynced(ctx, from, []telem.TimeStamp{1, 2})
		Expect(storage.Clone(from, to)).To(Succeed())
		Expect(MustSucceed(os.Stat(to)).Mode().Perm()).To(Equal(fs.FileMode(0o700)))
		Expect(os.RemoveAll(from)).To(Succeed())
		Expect(Stamps(ctx, to)).
			To(Equal([]telem.TimeStamp{telem.SecondTS, 2 * telem.SecondTS}))
	})

	It("Should follow a link to the data", func() {
		Expect(os.WriteFile(filepath.Join(from, "VERSION"), nil, 0o600)).To(Succeed())
		link := filepath.Join(GinkgoT().TempDir(), "link")
		Expect(os.Symlink(from, link)).To(Succeed())
		Expect(storage.Clone(link, to)).To(Succeed())
		Expect(filepath.Join(to, "VERSION")).To(BeARegularFile())
	})

	It("Should refuse data that a Core works on", func() {
		holdData(from)
		Expect(storage.Clone(from, to)).To(MatchError(locked, "storage.ErrLocked"))
		Expect(to).ToNot(BeAnExistingFile())
	})

	It("Should refuse a folder that no Core used, and add nothing to it", func() {
		Expect(os.Remove(filepath.Join(from, "LOCK"))).To(Succeed())
		Expect(storage.Clone(from, to)).To(MatchError(fs.ErrNotExist))
		Expect(os.ReadDir(from)).To(BeEmpty())
		Expect(to).ToNot(BeAnExistingFile())
	})

	It("Should refuse a link in place of the lock, and keep its target", func() {
		lock := filepath.Join(from, "LOCK")
		target := filepath.Join(GinkgoT().TempDir(), "target")
		Expect(os.WriteFile(target, []byte("text"), 0o600)).To(Succeed())
		Expect(os.Remove(lock)).To(Succeed())
		Expect(os.Symlink(target, lock)).To(Succeed())
		Expect(storage.Clone(from, to)).To(MatchError(unix.ELOOP))
		Expect(os.ReadFile(filepath.Clean(target))).To(BeEquivalentTo("text"))
	})

	It("Should refuse a link in the data, and leave no copy", func() {
		Expect(os.Symlink("/etc/hosts", filepath.Join(from, "kv"))).To(Succeed())
		Expect(storage.Clone(from, to)).To(MatchError(validate.ErrValidation))
		Expect(to).ToNot(BeAnExistingFile())
	})

	It("Should keep a folder that is there", func() {
		Expect(os.Mkdir(to, 0o700)).To(Succeed())
		Expect(storage.Clone(from, to)).To(MatchError(fs.ErrExist))
		Expect(to).To(BeADirectory())
	})
})
