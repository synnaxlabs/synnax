// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium_test

import (
	"fmt"
	"path"
	"sync"
	"sync/atomic"

	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
)

// crashes returns the crashes that each step of a change takes: one that keeps nothing
// that is not durable, one that keeps all of it, and unordered and ordered entries that
// each keep a part. A crash that keeps a part keeps each block of data with the chance
// data, and an unordered one tears a block with the chance torn.
func crashes(data, torn float64) []fault.CrashConfig {
	const keys = 6
	cfgs := make([]fault.CrashConfig, 0, 2+2*keys)
	cfgs = append(
		cfgs,
		fault.CrashConfig{},
		fault.CrashConfig{EntrySurvivalRate: 1, DataSurvivalRate: 1},
	)
	for key := range uint64(keys) {
		cfgs = append(
			cfgs,
			fault.CrashConfig{
				RunKey:            key,
				EntrySurvivalRate: 0.5,
				DataSurvivalRate:  data,
				TornRate:          torn,
			},
			fault.CrashConfig{
				RunKey:            key,
				EntrySurvivalRate: 0.5,
				EntriesOrdered:    true,
				DataSurvivalRate:  data,
			},
		)
	}
	return cfgs
}

// createCrashes are the crashes that each step after a create takes.
var createCrashes = crashes(0.5, 0.2)

// createImage is a crash image of a disk at one step after a create.
type createImage struct {
	disk *fault.FS
	step string
}

// createImager takes a crash image of disk for each of its crashes after each change to
// it while armed.
type createImager struct {
	disk *fault.FS
	// crashes, when set, replaces createCrashes.
	crashes []fault.CrashConfig
	err     error
	images  []createImage
	mu      sync.Mutex
	armed   atomic.Bool
}

func (m *createImager) take(step string) {
	if !m.armed.Load() {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	crashes := m.crashes
	if crashes == nil {
		crashes = createCrashes
	}
	for i, cfg := range crashes {
		image, err := m.disk.Crash(cfg)
		if err != nil {
			m.err = errors.Join(m.err, err)
			continue
		}
		m.images = append(m.images, createImage{
			disk: image,
			step: fmt.Sprintf("%s, crash %d", step, i),
		})
	}
}

// stepTaker takes a crash image of a disk at a step.
type stepTaker interface{ take(step string) }

// stepFS calls its imager after each change to the disk, in each directory.
type stepFS struct {
	xfs.FS
	m   stepTaker
	dir string
}

func (f stepFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	f.m.take("make of " + path.Join(f.dir, name))
	if err != nil {
		return nil, err
	}
	return stepFS{FS: sub, m: f.m, dir: path.Join(f.dir, name)}, nil
}

func (f stepFS) Open(name string, flag int) (xfs.File, error) {
	full := path.Join(f.dir, name)
	file, err := f.FS.Open(name, flag)
	f.m.take("open of " + full)
	if err != nil {
		return nil, err
	}
	return stepFile{File: file, m: f.m, name: full}, nil
}

func (f stepFS) Remove(name string) error {
	err := f.FS.Remove(name)
	f.m.take("remove of " + path.Join(f.dir, name))
	return err
}

func (f stepFS) Rename(from, to string) error {
	err := f.FS.Rename(from, to)
	f.m.take("rename of " + path.Join(f.dir, from))
	return err
}

func (f stepFS) SyncDir(name string) error {
	err := f.FS.SyncDir(name)
	f.m.take("sync of the directory " + path.Join(f.dir, name))
	return err
}

type stepFile struct {
	xfs.File
	m    stepTaker
	name string
}

func (f stepFile) Write(p []byte) (int, error) {
	n, err := f.File.Write(p)
	f.m.take("write of " + f.name)
	return n, err
}

func (f stepFile) WriteAt(p []byte, off int64) (int, error) {
	n, err := f.File.WriteAt(p, off)
	f.m.take("write of " + f.name)
	return n, err
}

func (f stepFile) Truncate(size int64) error {
	err := f.File.Truncate(size)
	f.m.take("truncate of " + f.name)
	return err
}

func (f stepFile) Sync() error {
	err := f.File.Sync()
	f.m.take("sync of " + f.name)
	return err
}
