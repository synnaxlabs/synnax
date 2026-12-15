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
	"context"
	"strings"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
)

var errRemove = errors.New("remove failed")

// running runs c until stop, which closes c, waits for Run, and returns the errors that
// c reported to failed, its OnFailed hook, joined.
func running(c *checkpoint.Owner, failed *calls) (stop func() error) {
	ran := make(chan error, 1)
	go func() { ran <- c.Run(context.Background()) }()
	return func() error {
		GinkgoHelper()
		c.Close()
		Eventually(ran).Should(Receive(BeNil()))
		failed.mu.Lock()
		defer failed.mu.Unlock()
		return errors.Join(failed.errs...)
	}
}

// lastFailure returns the generation and the error of the last call of failed.
func lastFailure(failed *calls) (uint64, error) {
	GinkgoHelper()
	failed.mu.Lock()
	defer failed.mu.Unlock()
	Expect(failed.generations).ToNot(BeEmpty())
	n := len(failed.generations) - 1
	return failed.generations[n], failed.errs[n]
}

// loadIDs returns the identities of the segments of the head of generation in fs and
// of the parts that it names.
func loadIDs(fs xfs.FS, generation uint64) []uint64 {
	GinkgoHelper()
	h, s := MustSucceed2(checkpoint.Read(fs, generation))
	MustSucceed(checkpoint.LoadParts(fs, h, s))
	var ids []uint64
	for _, ch := range s.Channels {
		for seg := range ch.All() {
			ids = append(ids, seg.ID)
		}
	}
	return ids
}

// headFailFS fails the second sync of each head file that fails names, which follows
// the write of its header sector, and each remove of it. refused counts the removes
// that it failed.
type headFailFS struct {
	xfs.FS
	fails   func(name string) bool
	refused *atomic.Int32
}

func (f headFailFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || !f.fails(name) {
		return file, err
	}
	return &headFailFile{File: file}, nil
}

func (f headFailFS) Remove(name string) error {
	if f.fails(name) {
		if ok, err := f.Exists(name); err != nil || ok {
			f.refused.Add(1)
			return errors.Join(err, errRemove)
		}
	}
	return f.FS.Remove(name)
}

type headFailFile struct {
	xfs.File
	syncs int
}

func (f *headFailFile) Sync() error {
	if f.syncs++; f.syncs == 2 {
		return errSync
	}
	return f.File.Sync()
}

var _ = Describe("Part undo check", func() {
	It("Should keep the parts of a failed head that the switch could not remove",
		func() {
			fs := headFailFS{
				FS:      xfs.NewMem(),
				fails:   func(name string) bool { return strings.HasSuffix(name, ".head") },
				refused: &atomic.Int32{},
			}
			failed := &calls{}
			c := MustSucceed(checkpoint.New(checkpoint.Config{
				FS:         fs,
				DB:         db,
				LogSize:    logSize,
				OnPrepared: func(uint64, error) {},
				OnFailed:   failed.on,
				Executor:   goExec,
				PartSize:   1,
			}))
			stop := running(c, failed)
			c.Head(2, withSealed(sealed(1, 10)))
			Expect(stop()).To(MatchError(errRemove))
			generation, err := lastFailure(failed)
			Expect(generation).To(Equal(uint64(2)))
			Expect(err).To(MatchError(errRemove))
			Expect(loadIDs(fs, 2)).To(Equal([]uint64{1, 100}))
		})

	It("Should write the next switch after a failed head that the switch could not "+
		"remove", func() {
		fs := headFailFS{
			FS:      xfs.NewMem(),
			fails:   func(name string) bool { return name == checkpoint.Name(2) },
			refused: &atomic.Int32{},
		}
		failed := &calls{}
		c := MustSucceed(checkpoint.New(checkpoint.Config{
			FS:         fs,
			DB:         db,
			LogSize:    logSize,
			OnPrepared: func(uint64, error) {},
			OnFailed:   failed.on,
			Executor:   goExec,
			PartSize:   1,
		}))
		stop := running(c, failed)
		c.Head(2, withSealed(sealed(1, 10)))
		// Head 2 fails once its remove does.
		Eventually(fs.refused.Load).Should(BeNumerically(">", 0))
		c.Head(3, withSealed(sealed(1, 10), sealed(2, 20)))
		Eventually(func() error { return readErr(fs, 3) }).
			WithTimeout(5 * time.Second).
			Should(Succeed())
		Expect(loadIDs(fs, 3)).To(Equal([]uint64{1, 2, 100}))
		// The clean of switch 3 cannot remove head 2. The next switch tries again.
		Expect(stop()).To(MatchError(errRemove))
		generation, err := lastFailure(failed)
		Expect(generation).To(Equal(uint64(3)))
		Expect(err).To(SatisfyAll(
			beMarked(checkpoint.ErrCleanFailed),
			MatchError(errRemove),
		))
	})
})
