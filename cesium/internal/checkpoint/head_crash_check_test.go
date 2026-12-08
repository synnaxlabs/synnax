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
	"fmt"
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	. "github.com/synnaxlabs/x/testutil"
)

// errStopped is the error of each operation at and after a crash point.
var errStopped = errors.New("stopped at the crash point")

// stopFS fails its operation of number at, counted from 0, and every later one, as a
// crash there stops the process. Reads do not count.
type stopFS struct {
	xfs.FS
	n, at int
}

func (f *stopFS) step() error {
	f.n++
	if f.n > f.at {
		return errStopped
	}
	return nil
}

func (f *stopFS) Open(name string, flag int) (xfs.File, error) {
	if err := f.step(); err != nil {
		return nil, err
	}
	file, err := f.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	return &stopFile{File: file, fs: f}, nil
}

func (f *stopFS) Remove(name string) error {
	if err := f.step(); err != nil {
		return err
	}
	return f.FS.Remove(name)
}

func (f *stopFS) SyncDir(name string) error {
	if err := f.step(); err != nil {
		return err
	}
	return f.FS.SyncDir(name)
}

type stopFile struct {
	xfs.File
	fs *stopFS
}

func (f *stopFile) WriteAt(p []byte, off int64) (int, error) {
	if err := f.fs.step(); err != nil {
		return 0, err
	}
	return f.File.WriteAt(p, off)
}

func (f *stopFile) Truncate(size int64) error {
	if err := f.fs.step(); err != nil {
		return err
	}
	return f.File.Truncate(size)
}

func (f *stopFile) Sync() error {
	if err := f.fs.step(); err != nil {
		return err
	}
	return f.File.Sync()
}

// candidates returns the sequence of each head in fs, newest first, that Read takes and
// whose logs all exist from its generation to the newest log, as recovery needs.
func candidates(fs xfs.FS) map[uint64]uint64 {
	GinkgoHelper()
	newest := uint64(0)
	for g := uint64(1); g <= 3; g++ {
		if MustSucceed(fs.Exists(log.Name(g))) {
			newest = g
		}
	}
	out := map[uint64]uint64{}
	for g := newest; g >= 1; g-- {
		chain := true
		for l := g; l <= newest; l++ {
			chain = chain && MustSucceed(fs.Exists(log.Name(l)))
		}
		if !chain {
			continue
		}
		if _, s, err := checkpoint.Read(fs, g); err == nil {
			out[g] = s.Sequence
		}
	}
	return out
}

// snapshot returns a snapshot of sequence.
func snapshot(sequence uint64) *state.Snapshot {
	s := sample(2)
	s.Sequence = sequence
	return s
}

var _ = Describe("Check: a crash in the switch of a head", func() {
	DescribeTable(
		"Should keep a head that recovery takes, the new head once Write "+
			"returns, and an older head beside the new one, at each crash point",
		func(breakSecond func(fs xfs.FS)) {
			var failures []string
			for at := 0; ; at++ {
				disk := MustSucceed(fault.New(fault.Config{RunKey: uint64(at)}))
				for g := uint64(1); g <= 3; g++ {
					Expect(log.Prepare(disk, g, 64<<10)).To(Succeed())
				}
				for g := uint64(1); g <= 2; g++ {
					Expect(checkpoint.Write(disk, db, g, snapshot(10*g))).To(Succeed())
				}
				breakSecond(disk)
				fs := &stopFS{FS: disk, at: at}
				wrote := checkpoint.Write(fs, db, 3, snapshot(30)) == nil
				done := wrote && checkpoint.Clean(fs, 3) == nil
				for key := range uint64(8) {
					image := MustSucceed(disk.Crash(fault.CrashConfig{
						RunKey:            key,
						DataSurvivalRate:  0.5,
						TornRate:          0.5,
						EntrySurvivalRate: 0.5,
					}))
					found := candidates(image)
					newest := uint64(0)
					for g, seq := range found {
						newest = max(newest, g)
						if seq != 10*g {
							failures = append(failures, fmt.Sprintf(
								"crash point %d, run key %d: head %d holds sequence %d",
								at, key, g, seq,
							))
						}
					}
					switch {
					case newest == 0:
						failures = append(failures, fmt.Sprintf(
							"crash point %d, run key %d: no head with its logs",
							at, key,
						))
					case wrote && newest != 3:
						failures = append(failures, fmt.Sprintf(
							"crash point %d, run key %d: head %d after Write of head 3 "+
								"returned",
							at,
							key,
							newest,
						))
					case newest == 3 && len(found) < 2:
						failures = append(failures, fmt.Sprintf(
							"crash point %d, run key %d: no older head beside head 3",
							at, key,
						))
					}
				}
				if done {
					break
				}
			}
			Expect(failures).To(BeEmpty())
		},
		Entry("with a whole second head", func(xfs.FS) {}),
		Entry("with a second head whose body fails its check", func(fs xfs.FS) {
			f := MustSucceed(fs.Open(checkpoint.Name(2), os.O_RDWR))
			info := MustSucceed(f.Stat())
			b := make([]byte, 1)
			MustSucceed(f.ReadAt(b, info.Size()-8))
			b[0] ^= 0xFF
			MustSucceed(f.WriteAt(b, info.Size()-8))
			Expect(f.Sync()).To(Succeed())
			Expect(f.Close()).To(Succeed())
		}),
		Entry(
			"with a second head that never reached its commit point",
			func(fs xfs.FS) {
				f := MustSucceed(fs.Open(checkpoint.Name(2), os.O_RDWR))
				MustSucceed(f.WriteAt(make([]byte, 512), 0))
				Expect(f.Sync()).To(Succeed())
				Expect(f.Close()).To(Succeed())
			},
		),
	)
})
