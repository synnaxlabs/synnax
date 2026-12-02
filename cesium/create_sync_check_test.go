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
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"sync"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// createCrashes are the crashes that each step after a create takes: one that keeps
// nothing that is not durable, one that keeps all of it, and unordered and ordered
// entries that each keep a part.
var createCrashes = func() []fault.CrashConfig {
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
				DataSurvivalRate:  0.5,
				TornRate:          0.2,
			},
			fault.CrashConfig{
				RunKey:            key,
				EntrySurvivalRate: 0.5,
				EntriesOrdered:    true,
				DataSurvivalRate:  0.5,
			},
		)
	}
	return cfgs
}()

// dataFile matches the name of a file that holds the committed data of a channel: its
// samples, or the index of its domains.
var dataFile = regexp.MustCompile(`^(\d+|index)\.domain$`)

// createImage is a crash image of a disk at one step after a create.
type createImage struct {
	disk *fault.FS
	step string
}

// createImager takes a crash image of disk for each of createCrashes after each change
// to it while armed.
type createImager struct {
	disk   *fault.FS
	err    error
	images []createImage
	mu     sync.Mutex
	armed  atomic.Bool
}

func (m *createImager) take(step string) {
	if !m.armed.Load() {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, cfg := range createCrashes {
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

// createImageFS calls its imager after each change to the disk, in each directory.
type createImageFS struct {
	xfs.FS
	m   *createImager
	dir string
}

func (f createImageFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	f.m.take("make of " + path.Join(f.dir, name))
	if err != nil {
		return nil, err
	}
	return createImageFS{FS: sub, m: f.m, dir: path.Join(f.dir, name)}, nil
}

func (f createImageFS) Open(name string, flag int) (xfs.File, error) {
	full := path.Join(f.dir, name)
	file, err := f.FS.Open(name, flag)
	f.m.take("open of " + full)
	if err != nil {
		return nil, err
	}
	return createImageFile{File: file, m: f.m, name: full}, nil
}

func (f createImageFS) Remove(name string) error {
	err := f.FS.Remove(name)
	f.m.take("remove of " + path.Join(f.dir, name))
	return err
}

func (f createImageFS) Rename(from, to string) error {
	err := f.FS.Rename(from, to)
	f.m.take("rename of " + path.Join(f.dir, from))
	return err
}

func (f createImageFS) SyncDir(name string) error {
	err := f.FS.SyncDir(name)
	f.m.take("sync of the directory " + path.Join(f.dir, name))
	return err
}

type createImageFile struct {
	xfs.File
	m    *createImager
	name string
}

func (f createImageFile) Write(p []byte) (int, error) {
	n, err := f.File.Write(p)
	f.m.take("write of " + f.name)
	return n, err
}

func (f createImageFile) WriteAt(p []byte, off int64) (int, error) {
	n, err := f.File.WriteAt(p, off)
	f.m.take("write of " + f.name)
	return n, err
}

func (f createImageFile) Truncate(size int64) error {
	err := f.File.Truncate(size)
	f.m.take("truncate of " + f.name)
	return err
}

func (f createImageFile) Sync() error {
	err := f.File.Sync()
	f.m.take("sync of " + f.name)
	return err
}

var _ = Describe("Create durability", func() {
	// dataIn reports whether fs holds a data file of key with bytes in it.
	dataIn := func(fs xfs.FS, key cesium.ChannelKey) bool {
		infos, err := fs.List(channelKeyToPath(key))
		if err != nil {
			return false
		}
		for _, info := range infos {
			if dataFile.MatchString(info.Name()) && info.Size() > 0 {
				return true
			}
		}
		return false
	}
	// metaIn reports whether fs holds the whole meta file of key: JSON that a crash
	// did not cut or zero.
	metaIn := func(fs xfs.FS, key cesium.ChannelKey) bool {
		data, err := xfs.ReadFile(fs, path.Join(channelKeyToPath(key), "meta.json"))
		return err == nil && len(data) > 0 && json.Valid(data)
	}

	// createAndWrite creates an index and a data channel in one call, then writes and
	// commits to both three times. It returns a crash image of each step after the
	// create returns, and the keys of the channels.
	createAndWrite := func(ctx SpecContext) ([]createImage, []cesium.ChannelKey) {
		GinkgoHelper()
		disk := MustSucceed(fault.New(fault.Config{}))
		m := &createImager{disk: disk}
		db := openDBOnFS(ctx, createImageFS{FS: disk, m: m})
		stop := GoRun(ctx, db.Run)
		index, data := GenerateChannelKey(), GenerateChannelKey()
		keys := []cesium.ChannelKey{index, data}
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{
				Key:      index,
				Name:     "index",
				IsIndex:  true,
				DataType: telem.TimestampT,
			},
			cesium.Channel{
				Key:      data,
				Name:     "data",
				Index:    index,
				DataType: telem.Int64T,
			},
		)).To(Succeed())
		m.armed.Store(true)
		m.take("return of CreateChannel")
		for i := range 3 {
			first := telem.TimeStamp(10*i + 1)
			Expect(db.Write(ctx, first*telem.SecondTS, telem.MultiFrame(
				keys,
				[]telem.Series{
					telem.NewSeriesSecondsTSV(first, first+1),
					telem.NewSeriesV[int64](1, 2),
				},
			))).To(Succeed())
			m.take(fmt.Sprintf("return of write %d", i+1))
		}
		Expect(stop()).To(Succeed())
		Expect(db.Close()).To(Succeed())
		m.take("return of Close")
		Expect(m.err).ToNot(HaveOccurred())
		Expect(m.images).ToNot(BeEmpty())
		return m.images, keys
	}

	It("Should never leave the data of a channel beside a missing or damaged meta "+
		"file, at a crash at any step after CreateChannel returns",
		func(ctx SpecContext) {
			images, keys := createAndWrite(ctx)
			withData := 0
			for _, img := range images {
				for _, key := range keys {
					if !dataIn(img.disk, key) {
						continue
					}
					withData++
					Expect(metaIn(img.disk, key)).To(
						BeTrue(),
						"channel %d holds data beside a missing or damaged meta file "+
							"after a crash at the %s",
						key,
						img.step,
					)
				}
			}
			Expect(withData).To(BeNumerically(">", 0))
		})

	It(
		"Should keep the whole meta file of each channel that CreateChannel created, at "+
			"a crash at any step after it returns",
		func(ctx SpecContext) {
			images, keys := createAndWrite(ctx)
			for _, img := range images {
				for _, key := range keys {
					Expect(metaIn(img.disk, key)).To(
						BeTrue(),
						"channel %d has no whole meta file after a crash at the %s",
						key,
						img.step,
					)
				}
			}
		},
	)
})
