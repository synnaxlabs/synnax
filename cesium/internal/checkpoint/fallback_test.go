// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package checkpoint_test

import (
	"math"
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
)

type cleanupFS struct {
	xfs.FS
	failedLists  int
	failedRemove string
}

func (f *cleanupFS) List(name string) ([]os.FileInfo, error) {
	if f.failedLists > 0 {
		f.failedLists--
		return nil, errRead
	}
	return f.FS.List(name)
}

func (f *cleanupFS) Remove(name string) error {
	if name == f.failedRemove {
		f.failedRemove = ""
		return errSync
	}
	return f.FS.Remove(name)
}

var _ = Describe("Cleanup after fallback", func() {
	const (
		second = "0000000000000002.part"
		third  = "0000000000000003.part"
	)
	var (
		fs       *opFS
		cfg      checkpoint.Config
		failures *calls
	)
	load := func(g uint64) *checkpoint.Index {
		GinkgoHelper()
		h, s := MustSucceed2(checkpoint.Read(fs, g))
		return MustSucceed(checkpoint.LoadParts(fs, h, s))
	}
	// cut returns the state after a delete of segment 2, with the kill that log 4
	// holds.
	cut := func() *state.Snapshot {
		return withKills(withSealed(sealed(1, 10)), 4, 2)
	}
	BeforeEach(func() {
		fs = newOpFS(xfs.NewMem())
		failures = &calls{}
		cfg = checkpoint.Config{
			FS:         fs,
			DB:         db,
			LogSize:    logSize,
			OnPrepared: func(uint64, error) {},
			OnFailed:   failures.on,
			Executor:   goExec,
			PartSize:   1,
		}
		for g := uint64(4); g <= 7; g++ {
			Expect(log.Prepare(fs, g, logSize)).To(Succeed())
		}
		c := MustSucceed(checkpoint.New(cfg))
		c.Head(4, withSealed(sealed(1, 10), sealed(2, 20)))
		c.Head(5, cut())
		start(c)()
		Expect(failures.errs).To(BeEmpty())
		Expect(fs.Exists(second)).To(BeTrue())

		fs.flipped = checkpoint.Name(5)
		fs.Flip(0, 2)
		Expect(checkpoint.Read(fs, 5)).Error().To(MatchError(place.ErrCorrupt))
		cfg.Live, cfg.Parts = 4, load(4)
	})

	It("Should keep the newer head readable after two bad reads", func() {
		start(MustSucceed(checkpoint.New(cfg)))()
		Expect(failures.errs).To(BeEmpty())
		load(5)
	})

	It("Should reserve the skipped part until its head leaves the root", func() {
		fs.Flip(0, 2)
		c := MustSucceed(checkpoint.New(cfg))
		c.Head(6, cut())
		start(c)()
		Expect(failures.errs).To(BeEmpty())
		Expect(fs.Exists(third)).To(BeTrue())
		load(4)
		load(5)
		cfg.Live, cfg.Parts = 6, load(6)
		var dropped []uint64
		cfg.OnParted = func(
			_ uint64,
			_ []state.Tag,
			_ []state.PartRange,
			_ []state.Part,
			_ []state.Kill,
			ids []uint64,
		) {
			dropped = append(dropped, ids...)
		}
		c = MustSucceed(checkpoint.New(cfg))
		Expect(dropped).To(BeEmpty())
		c.Head(7, cut())
		start(c)()
		Expect(failures.errs).To(BeEmpty())
		Expect(fs.Exists(checkpoint.Name(5))).To(BeFalse())
		Expect(dropped).To(Equal([]uint64{2}))
		for _, id := range dropped {
			Expect(fs.Remove(checkpoint.PartName(id))).To(Succeed())
		}
		Expect(fs.SyncDir("")).To(Succeed())
		Expect(fs.Exists(second)).To(BeFalse())
		load(6)
		load(7)
	})

	It("Should keep the parts if the root sync after head removal fails", func() {
		cfg.Live, cfg.Parts = 5, load(5)
		Expect(fs.Remove(log.Name(4))).To(Succeed())
		fs.failDir = fs.dirs + 1
		start(MustSucceed(checkpoint.New(cfg)))()
		Expect(failures.errs).To(HaveLen(1))
		Expect(failures.errs[0]).To(MatchError(errSync))
		Expect(fs.Exists(partFile)).To(BeTrue())
	})

	DescribeTable("Should list the root before allocating a part",
		func(n int, failed []uint64) {
			cfg.FS = &cleanupFS{FS: fs, failedLists: n}
			prepared := &calls{}
			cfg.OnPrepared = prepared.on
			c := MustSucceed(checkpoint.New(cfg))
			if n == 1 {
				c.Prepare(8)
			}
			c.Head(6, cut())
			c.Head(7, cut())
			start(c)()
			if n == 1 {
				Expect(prepared.generations).To(Equal([]uint64{8}))
				Expect(prepared.errs[0]).ToNot(HaveOccurred())
			}
			Expect(failures.generations).To(Equal(failed))
			for _, err := range failures.errs {
				Expect(err).To(MatchError(errRead))
			}
			Expect(fs.Exists(third)).To(BeTrue())
			load(7)
		},
		Entry("after the startup listing fails", 1, []uint64{4}),
		Entry("after the next head also fails to list", 2, []uint64{4, 6}),
	)

	It("Should use a successful listing even when its cleanup fails", func() {
		cfg.FS = &cleanupFS{FS: fs, failedLists: 1}
		fs.failDir = fs.dirs + 1
		c := MustSucceed(checkpoint.New(cfg))
		c.Head(6, cut())
		start(c)()
		Expect(failures.generations).To(Equal([]uint64{4, 4}))
		Expect(failures.errs[0]).To(MatchError(errRead))
		Expect(failures.errs[1]).To(MatchError(errSync))
		Expect(fs.Exists(third)).To(BeTrue())
		load(5)
		load(6)
	})

	It("Should keep the part of a head whose removal failed", func() {
		cfg.Live, cfg.Parts = 5, load(5)
		Expect(fs.Remove(log.Name(4))).To(Succeed())
		cfg.FS = &cleanupFS{FS: fs, failedRemove: checkpoint.Name(4)}
		start(MustSucceed(checkpoint.New(cfg)))()
		Expect(failures.errs).To(HaveLen(1))
		Expect(failures.errs[0]).To(MatchError(errSync))
		load(4)
	})

	DescribeTable("Should reserve a part ID until its removal is durable",
		func(syncFailed bool) {
			Expect(fs.Remove(checkpoint.Name(5))).To(Succeed())
			if syncFailed {
				fs.failDir = fs.dirs + 2
			} else {
				cfg.FS = &cleanupFS{FS: fs, failedRemove: second}
			}
			c := MustSucceed(checkpoint.New(cfg))
			c.Head(6, cut())
			start(c)()
			Expect(failures.generations).To(Equal([]uint64{4}))
			Expect(failures.errs[0]).To(MatchError(errSync))
			Expect(fs.Exists(second)).To(BeFalse())
			Expect(fs.Exists(third)).To(BeTrue())
			load(6)
		},
		Entry("when removal fails", false),
		Entry("when the directory sync fails", true),
	)

	It("Should retry only failed startup removals while cover holds a part", func() {
		Expect(fs.Remove(checkpoint.Name(5))).To(Succeed())
		part := MustSucceed(fs.Open(third, os.O_CREATE|os.O_RDWR))
		Expect(part.Close()).To(Succeed())
		Expect(log.Prepare(fs, 8, logSize)).To(Succeed())
		f := &cleanupFS{FS: fs, failedRemove: second}
		cfg.FS = &cleanupFS{FS: f, failedRemove: second}
		var dropped []uint64
		cfg.OnParted = func(
			_ uint64,
			_ []state.Tag,
			_ []state.PartRange,
			_ []state.Part,
			_ []state.Kill,
			ids []uint64,
		) {
			dropped = append(dropped, ids...)
		}
		c := MustSucceed(checkpoint.New(cfg))
		for g := uint64(6); g <= 8; g++ {
			c.Head(g, cut())
		}
		start(c)()
		Expect(failures.generations).To(Equal([]uint64{4, 6}))
		Expect(failures.errs[1]).To(MatchError(errSync))
		Expect(errors.Is(failures.errs[1], checkpoint.ErrCleanFailed)).To(BeTrue())
		Expect(fs.Exists(second)).To(BeFalse())
		Expect(fs.Exists(third)).To(BeFalse())
		Expect(fs.Exists(checkpoint.PartName(4))).To(BeTrue())
		Expect(dropped).To(Equal([]uint64{1}))
		Expect(fs.Exists(partFile)).To(BeTrue())
		load(8)
	})

	It("Should reject a two-part switch if only one ID is left", func() {
		c := MustSucceed(checkpoint.New(cfg))
		s := withKills(withSealed(sealed(1, 10), sealed(3, 30)), 4, 2)
		s.Limits.Parts = math.MaxUint64 - 1
		c.Head(6, s)
		before := len(fs.Ops())
		start(c)()
		Expect(fs.Ops()[before:]).NotTo(ContainElement(HavePrefix("write ")))
		Expect(fs.Exists("fffffffffffffffe.part")).To(BeFalse())
		Expect(fs.Exists("ffffffffffffffff.part")).To(BeFalse())
		Expect(fs.Exists(checkpoint.Name(6))).To(BeFalse())
		Expect(failures.errs).To(HaveLen(1))
		Expect(failures.errs[0]).To(MatchError(ContainSubstring("part identities")))
	})

	It(
		"Should keep a retained last ID and still commit a head with no new parts",
		func() {
			const last = "ffffffffffffffff.part"
			f := MustSucceed(fs.Open(last, os.O_CREATE|os.O_RDWR))
			Expect(f.Close()).To(Succeed())
			c := MustSucceed(checkpoint.New(cfg))
			one, two := sealed(1, 10), sealed(2, 20)
			one.Part, two.Part = 1, 1
			c.Head(6, withSealed(one, two))
			c.Head(7, withKills(withSealed(one), 6, 2))
			start(c)()
			Expect(failures.generations).To(Equal([]uint64{7}))
			Expect(failures.errs[0]).To(MatchError(ContainSubstring("part identities")))
			load(6)
		},
	)
})
