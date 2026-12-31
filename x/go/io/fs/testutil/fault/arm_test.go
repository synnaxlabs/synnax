// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package fault_test

import (
	"os"
	"syscall"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Arm", func() {
	var disk *fault.FS
	BeforeEach(func() { disk = MustSucceed(fault.New(fault.Config{})) })
	write := func(f xfs.File, b string) error {
		GinkgoHelper()
		_, err := f.Write([]byte(b))
		return err
	}

	It("Should fail the sync at SyncErrorAt, counted from the arm", func() {
		f := MustSucceed(disk.Open("a", os.O_CREATE|os.O_RDWR))
		Expect(write(f, "a")).To(Succeed())
		Expect(f.Sync()).To(Succeed())
		Expect(disk.Arm(fault.Config{SyncErrorAt: 2})).To(Succeed())
		Expect(write(f, "b")).To(Succeed())
		Expect(f.Sync()).To(Succeed())
		Expect(write(f, "c")).To(Succeed())
		Expect(f.Sync()).To(MatchError(syscall.EIO))
		Expect(write(f, "d")).To(Succeed())
		Expect(f.Sync()).To(Succeed())
		Expect(f.Close()).To(Succeed())
	})

	It("Should not count a sync with no change toward SyncErrorAt", func() {
		f := MustSucceed(disk.Open("a", os.O_CREATE|os.O_RDWR))
		Expect(disk.Arm(fault.Config{SyncErrorAt: 1})).To(Succeed())
		Expect(f.Sync()).To(Succeed())
		Expect(write(f, "a")).To(Succeed())
		Expect(f.Sync()).To(MatchError(syscall.EIO))
		Expect(f.Close()).To(Succeed())
	})

	It("Should refuse a config with a rate above 1", func() {
		Expect(disk.Arm(fault.Config{SyncErrorRate: 2})).
			To(MatchError(ContainSubstring("sync_error_rate")))
	})
})

var _ = Describe("Fill", func() {
	It("Should leave room bytes past what the disk holds", func() {
		disk := MustSucceed(fault.New(fault.Config{}))
		f := MustSucceed(disk.Open("a", os.O_CREATE|os.O_RDWR))
		MustSucceed(f.Write(make([]byte, 1<<20)))
		disk.Fill(3)
		n, err := f.Write([]byte("abcde"))
		Expect(err).To(MatchError(syscall.ENOSPC))
		Expect(n).To(Equal(3))
		Expect(f.Close()).To(Succeed())
	})

	It("Should cap a disk that holds no bytes at a room of zero", func() {
		disk := MustSucceed(fault.New(fault.Config{}))
		f := MustSucceed(disk.Open("a", os.O_CREATE|os.O_RDWR))
		disk.Fill(0)
		n, err := f.Write([]byte("a"))
		Expect(err).To(MatchError(syscall.ENOSPC))
		Expect(n).To(BeZero())
		Expect(f.Close()).To(Succeed())
	})

	It("Should take each growth of a file from the room", func() {
		disk := MustSucceed(fault.New(fault.Config{}))
		f := MustSucceed(disk.Open("a", os.O_CREATE|os.O_RDWR))
		disk.Fill(5)
		Expect(f.Write([]byte("ab"))).To(Equal(2))
		Expect(f.Truncate(4)).To(Succeed())
		n, err := f.WriteAt([]byte("xyz"), 4)
		Expect(err).To(MatchError(syscall.ENOSPC))
		Expect(n).To(Equal(1))
		Expect(f.Close()).To(Succeed())
	})

	It("Should keep the Capacity of the Config under a larger room", func() {
		disk := MustSucceed(fault.New(fault.Config{Capacity: 4}))
		f := MustSucceed(disk.Open("a", os.O_CREATE|os.O_RDWR))
		disk.Fill(1 << 20)
		n, err := f.Write([]byte("abcde"))
		Expect(err).To(MatchError(syscall.ENOSPC))
		Expect(n).To(Equal(4))
		Expect(f.Close()).To(Succeed())
	})

	DescribeTable("Should give no room back for space that the disk frees after it",
		func(free func(disk *fault.FS, a xfs.File)) {
			disk := MustSucceed(fault.New(fault.Config{}))
			a := MustSucceed(disk.Open("a", os.O_CREATE|os.O_RDWR))
			MustSucceed(a.Write(make([]byte, 1<<20)))
			b := MustSucceed(disk.Open("b", os.O_CREATE|os.O_RDWR))
			disk.Fill(3)
			free(disk, a)
			n, err := b.Write([]byte("abcde"))
			Expect(err).To(MatchError(syscall.ENOSPC))
			Expect(n).To(Equal(3))
			Expect(b.Close()).To(Succeed())
		},
		Entry("a remove of a closed file", func(disk *fault.FS, a xfs.File) {
			Expect(a.Close()).To(Succeed())
			Expect(disk.Remove("a")).To(Succeed())
		}),
		Entry("the last close of a removed file", func(disk *fault.FS, a xfs.File) {
			Expect(disk.Remove("a")).To(Succeed())
			Expect(a.Close()).To(Succeed())
		}),
		Entry("a truncate to a shorter length", func(disk *fault.FS, a xfs.File) {
			Expect(a.Truncate(0)).To(Succeed())
			Expect(a.Close()).To(Succeed())
		}),
	)
})

var _ = Describe("Free", func() {
	It("Should take a write past the room of a Fill again", func() {
		disk := MustSucceed(fault.New(fault.Config{}))
		f := MustSucceed(disk.Open("a", os.O_CREATE|os.O_RDWR))
		disk.Fill(3)
		n, err := f.Write([]byte("abcde"))
		Expect(err).To(MatchError(syscall.ENOSPC))
		Expect(n).To(Equal(3))
		disk.Free()
		Expect(f.Write(make([]byte, 1<<20))).To(Equal(1 << 20))
		Expect(f.Close()).To(Succeed())
	})

	It("Should keep the Capacity of the Config", func() {
		disk := MustSucceed(fault.New(fault.Config{Capacity: 4}))
		f := MustSucceed(disk.Open("a", os.O_CREATE|os.O_RDWR))
		disk.Fill(1 << 20)
		disk.Free()
		n, err := f.Write([]byte("abcde"))
		Expect(err).To(MatchError(syscall.ENOSPC))
		Expect(n).To(Equal(4))
		Expect(f.Close()).To(Succeed())
	})
})

var _ = Describe("Unsynced", func() {
	It("Should report a written block or a created entry until a sync makes it "+
		"durable", func() {
		disk := MustSucceed(fault.New(fault.Config{}))
		Expect(disk.Unsynced()).To(BeFalse())
		f := MustSucceed(disk.Open("a", os.O_CREATE|os.O_RDWR))
		Expect(disk.Unsynced()).To(BeTrue())
		Expect(disk.SyncDir("")).To(Succeed())
		Expect(disk.Unsynced()).To(BeFalse())
		MustSucceed(f.Write([]byte("a")))
		Expect(disk.Unsynced()).To(BeTrue())
		Expect(f.Sync()).To(Succeed())
		Expect(disk.Unsynced()).To(BeFalse())
		Expect(f.Close()).To(Succeed())
	})

	It("Should report no change under a directory whose removal is durable", func() {
		disk := MustSucceed(fault.New(fault.Config{}))
		MustSucceed(disk.Sub("tmp"))
		f := MustSucceed(disk.Open("tmp/f", os.O_CREATE|os.O_RDWR))
		Expect(f.Close()).To(Succeed())
		Expect(disk.Remove("tmp")).To(Succeed())
		Expect(disk.SyncDir("")).To(Succeed())
		Expect(disk.Unsynced()).To(BeFalse())
	})

	It("Should keep the changes under a directory that a durable rename moved", func() {
		disk := MustSucceed(fault.New(fault.Config{}))
		MustSucceed(disk.Sub("tmp"))
		f := MustSucceed(disk.Open("tmp/f", os.O_CREATE|os.O_RDWR))
		Expect(f.Close()).To(Succeed())
		Expect(disk.Rename("tmp", "kept")).To(Succeed())
		Expect(disk.SyncDir("")).To(Succeed())
		Expect(disk.Unsynced()).To(BeTrue())
		Expect(disk.SyncDir("kept")).To(Succeed())
		Expect(disk.Unsynced()).To(BeFalse())
	})

	It("Should keep the changes under a directory that the durable tree holds after "+
		"its removal", func() {
		disk := MustSucceed(fault.New(fault.Config{}))
		MustSucceed(disk.Sub("a/x"))
		MustSucceed(disk.Sub("trash"))
		Expect(disk.SyncDir("")).To(Succeed())
		f := MustSucceed(disk.Open("a/x/f", os.O_CREATE|os.O_RDWR))
		Expect(f.Close()).To(Succeed())
		Expect(disk.Rename("a/x", "trash/x")).To(Succeed())
		Expect(disk.Remove("trash/x")).To(Succeed())
		// The sync of a makes the rename durable in a and trash, and the remove stays
		// pending, so a crash that loses the remove shows trash/x.
		Expect(disk.SyncDir("a")).To(Succeed())
		Expect(disk.Unsynced()).To(BeTrue())
		image := MustSucceed(disk.Crash(fault.CrashConfig{EntriesOrdered: true}))
		Expect(image.Exists("trash/x/f")).To(BeTrue())
	})

	It("Should keep the changes under a directory that only a pending change links",
		func() {
			disk := MustSucceed(fault.New(fault.Config{}))
			MustSucceed(disk.Sub("a"))
			MustSucceed(disk.Sub("tmp"))
			Expect(disk.SyncDir("")).To(Succeed())
			MustSucceed(disk.Sub("a/y"))
			f := MustSucceed(disk.Open("a/y/f", os.O_CREATE|os.O_RDWR))
			Expect(f.Close()).To(Succeed())
			Expect(disk.Remove("a/y")).To(Succeed())
			// The durable removal of tmp drops the changes that no crash can show. The
			// pending create of y in a can still show y.
			Expect(disk.Remove("tmp")).To(Succeed())
			Expect(disk.SyncDir("")).To(Succeed())
			shown := false
			for runKey := range uint64(64) {
				image := MustSucceed(disk.Crash(fault.CrashConfig{
					RunKey:            runKey,
					EntrySurvivalRate: 0.5,
				}))
				if MustSucceed(image.Exists("a/y/f")) {
					shown = true
					break
				}
			}
			Expect(shown).To(BeTrue(), "no crash image shows a/y/f")
		})
})

var _ = Describe("ReadFaultAt", func() {
	It("Should flip one bit of the block read of that number, and give a fault",
		func() {
			disk := MustSucceed(fault.New(fault.Config{}))
			f := MustSucceed(disk.Open("a", os.O_CREATE|os.O_RDWR))
			MustSucceed(f.Write([]byte("hello world")))
			Expect(f.Sync()).To(Succeed())
			Expect(f.Close()).To(Succeed())
			Expect(disk.SyncDir("")).To(Succeed())
			image := MustSucceed(disk.Crash(fault.CrashConfig{
				Image: fault.Config{ReadFaultAt: 2},
			}))
			g := MustSucceed(image.Open("a", os.O_RDONLY))
			b := make([]byte, 11)
			MustSucceed(g.ReadAt(b, 0))
			Expect(string(b)).To(Equal("hello world"))
			Expect(image.ReadFaults()).To(BeEmpty())
			MustSucceed(g.ReadAt(b, 0))
			Expect(string(b)).ToNot(Equal("hello world"))
			Expect(image.ReadFaults()).To(HaveLen(1))
			Expect(g.Close()).To(Succeed())
		})
})
