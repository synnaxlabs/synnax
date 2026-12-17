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
	"os"
	"slices"
	"strings"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
)

// headSyncFailFS fails the second sync of the head file name, the sync of its header
// sector, and keeps every other call.
type headSyncFailFS struct {
	xfs.FS
	name string
}

func (f headSyncFailFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || name != f.name {
		return file, err
	}
	return &headFailFile{File: file}, nil
}

// partNames returns the names of the part files in the root of fs, in order.
func partNames(fs xfs.FS) []string {
	GinkgoHelper()
	var names []string
	for _, e := range MustSucceed(fs.List("")) {
		if strings.HasSuffix(e.Name(), ".part") {
			names = append(names, e.Name())
		}
	}
	slices.Sort(names)
	return names
}

// partOwner returns an owner of fs that moves every sealed segment to a part, and the
// calls of its OnFailed hook. The owner runs until stop.
func partOwner(fs xfs.FS) (c *checkpoint.Owner, failed *calls, stop func() error) {
	GinkgoHelper()
	failed = &calls{}
	c = MustSucceed(checkpoint.New(checkpoint.Config{
		FS:         fs,
		DB:         db,
		LogSize:    logSize,
		OnPrepared: func(uint64, error) {},
		OnFailed:   failed.on,
		Executor:   goExec,
		PartSize:   1,
	}))
	return c, failed, running(c, failed)
}

// keys returns the keys of the channels of the head of generation in fs and its parts.
func keys(fs xfs.FS, generation uint64) []uint32 {
	GinkgoHelper()
	h, s := MustSucceed2(checkpoint.Read(fs, generation))
	MustSucceed(checkpoint.LoadParts(fs, h, s))
	out := make([]uint32, 0, len(s.Channels))
	for _, ch := range s.Channels {
		out = append(out, ch.Key)
	}
	return out
}

var _ = Describe("Check: the parts that a switch keeps, drops, and undoes", func() {
	It("Should keep each part that the older head names, so that a recovery that "+
		"falls back to the older head still loads it", func() {
		fs := xfs.NewMem()
		// The logs of generations 2 and 3 exist, so head 2 is the older head that the
		// clean of switch 3 keeps.
		for _, g := range []uint64{2, 3} {
			f := MustSucceed(fs.Open(log.Name(g), os.O_CREATE|os.O_RDWR))
			Expect(f.Close()).To(Succeed())
		}
		c, _, stop := partOwner(fs)
		c.Head(2, withSealed(sealed(1, 10)))
		Eventually(func() error { return readErr(fs, 2) }).Should(Succeed())
		// Switch 3 kills segment 1, so no record of the part of head 2 lives.
		c.Head(3, withKills(withSealed(sealed(2, 20)), 3, 1))
		Expect(stop()).To(Succeed())
		Expect(loadIDs(fs, 3)).To(Equal([]uint64{2, 100}))
		Expect(loadIDs(fs, 2)).To(Equal([]uint64{1, 100}))
	})

	It("Should drop the records of a key that the state no longer holds from a part "+
		"that the switch keeps", func() {
		fs := xfs.NewMem()
		c, _, stop := partOwner(fs)
		s := withSealed(sealed(1, 10), sealed(2, 20), sealed(3, 30))
		other := sealed(4, 40)
		other.Clock = 6
		s.Channels = append(s.Channels, state.NewChannel(6, other))
		c.Head(2, s)
		Eventually(func() error { return readErr(fs, 2) }).Should(Succeed())
		Expect(keys(fs, 2)).To(Equal([]uint32{5, 6}))
		// A Drop of key 6 kills all its records at switch 3. Three of the four records
		// of the part live, so the switch keeps the part.
		dropped := withSealed(sealed(1, 10), sealed(2, 20), sealed(3, 30))
		dropped.Kills = append(
			dropped.Kills,
			state.Kill{Key: 6, All: true, Generation: 3},
		)
		c.Head(3, dropped)
		Expect(stop()).To(Succeed())
		Expect(partNames(fs)).To(Equal([]string{partFile}))
		Expect(keys(fs, 3)).To(Equal([]uint32{5}))
		Expect(loadIDs(fs, 3)).To(Equal([]uint64{1, 2, 3, 100}))
	})

	It("Should write a part again under a new identity when exactly half of its "+
		"records are dead, and hand the old part to OnParted once neither of the "+
		"last two heads names it", func() {
		fs := xfs.NewMem()
		var (
			mu sync.Mutex
			// dropped holds the parts that each switch dropped, in switch order.
			dropped [][]uint64
		)
		failed := &calls{}
		c := MustSucceed(checkpoint.New(checkpoint.Config{
			FS:         fs,
			DB:         db,
			LogSize:    logSize,
			OnPrepared: func(uint64, error) {},
			OnFailed:   failed.on,
			Executor:   goExec,
			PartSize:   1,
			OnParted: func(
				_ uint64,
				_ []state.Tag,
				_ []state.PartRange,
				_ []state.Part,
				_ []state.Kill,
				ids []uint64,
			) {
				mu.Lock()
				defer mu.Unlock()
				dropped = append(dropped, ids)
			},
		}))
		stop := running(c, failed)
		c.Head(2, withSealed(sealed(1, 10), sealed(2, 20)))
		Eventually(func() error { return readErr(fs, 2) }).Should(Succeed())
		Expect(partNames(fs)).To(Equal([]string{partFile}))
		// Head 2 still names part 1, so a read may still use it after switch 3.
		c.Head(3, withKills(withSealed(sealed(2, 20)), 3, 1))
		Eventually(func() error { return readErr(fs, 3) }).Should(Succeed())
		Expect(loadIDs(fs, 3)).To(Equal([]uint64{2, 100}))
		c.Head(4, withSealed(sealed(2, 20)))
		Expect(stop()).To(Succeed())
		Expect(partNames(fs)).To(Equal([]string{partFile, "0000000000000002.part"}))
		Expect(loadIDs(fs, 4)).To(Equal([]uint64{2, 100}))
		mu.Lock()
		defer mu.Unlock()
		Expect(dropped).To(HaveLen(3))
		Expect(dropped[0]).To(BeEmpty())
		Expect(dropped[1]).To(BeEmpty())
		Expect(dropped[2]).To(Equal([]uint64{1}))
	})

	It("Should remove the parts of a head that it could not write, and name only "+
		"parts on disk in the next head", func() {
		fs := headSyncFailFS{FS: xfs.NewMem(), name: checkpoint.Name(2)}
		c, failed, stop := partOwner(fs)
		c.Head(2, withSealed(sealed(1, 10)))
		Eventually(func() int {
			failed.mu.Lock()
			defer failed.mu.Unlock()
			return len(failed.errs)
		}).Should(Equal(1))
		generation, err := lastFailure(failed)
		Expect(generation).To(Equal(uint64(2)))
		Expect(err).To(MatchError(errSync))
		Expect(fs.Exists(checkpoint.Name(2))).To(BeFalse())
		Expect(partNames(fs)).To(BeEmpty())
		c.Head(3, withSealed(sealed(1, 10)))
		Expect(stop()).To(MatchError(errSync))
		Expect(loadIDs(fs, 3)).To(Equal([]uint64{1, 100}))
	})
})
