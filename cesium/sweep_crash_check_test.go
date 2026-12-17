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
	"os"
	"path"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// snapFS calls onEvent after each call that changes the disk.
type snapFS struct {
	inner   xfs.FS
	onEvent func()
}

func (s *snapFS) Open(name string, flag int) (xfs.File, error) {
	f, err := s.inner.Open(name, flag)
	if err != nil {
		return nil, err
	}
	if flag&os.O_CREATE != 0 {
		s.onEvent()
	}
	return &snapFile{File: f, onEvent: s.onEvent}, nil
}

func (s *snapFS) Sub(name string) (xfs.FS, error) {
	sub, err := s.inner.Sub(name)
	if err != nil {
		return nil, err
	}
	s.onEvent()
	return &snapFS{inner: sub, onEvent: s.onEvent}, nil
}

func (s *snapFS) List(name string) ([]xfs.FileInfo, error) { return s.inner.List(name) }
func (s *snapFS) Exists(name string) (bool, error) {
	return s.inner.Exists(name)
}
func (s *snapFS) Stat(name string) (xfs.FileInfo, error) { return s.inner.Stat(name) }

func (s *snapFS) Remove(name string) error {
	err := s.inner.Remove(name)
	s.onEvent()
	return err
}

func (s *snapFS) Rename(o, n string) error {
	err := s.inner.Rename(o, n)
	s.onEvent()
	return err
}

func (s *snapFS) SyncDir(name string) error {
	err := s.inner.SyncDir(name)
	s.onEvent()
	return err
}

type snapFile struct {
	xfs.File
	onEvent func()
}

func (f *snapFile) Write(p []byte) (int, error) {
	n, err := f.File.Write(p)
	f.onEvent()
	return n, err
}

func (f *snapFile) WriteAt(p []byte, off int64) (int, error) {
	n, err := f.File.WriteAt(p, off)
	f.onEvent()
	return n, err
}

func (f *snapFile) Truncate(size int64) error {
	err := f.File.Truncate(size)
	f.onEvent()
	return err
}

func (f *snapFile) Sync() error {
	err := f.File.Sync()
	f.onEvent()
	return err
}

// syncAll makes every file and directory under dir durable.
func syncAll(f *fault.FS, dir string) {
	GinkgoHelper()
	for _, i := range MustSucceed(f.List(dir)) {
		p := path.Join(dir, i.Name())
		if i.IsDir() {
			syncAll(f, p)
			continue
		}
		h := MustSucceed(f.Open(p, os.O_RDWR))
		Expect(h.Sync()).To(Succeed())
		Expect(h.Close()).To(Succeed())
	}
	Expect(f.SyncDir(dir)).To(Succeed())
}

// crashImages returns the FS that takes a crash image of disk at each event while
// armed, and the images it took.
func crashImages(
	disk *fault.FS,
	armed *atomic.Bool,
	cfg fault.CrashConfig,
) (*snapFS, *[]*fault.FS) {
	images := &[]*fault.FS{}
	return &snapFS{inner: disk, onEvent: func() {
		if armed.Load() {
			*images = append(*images, MustSucceed(disk.Crash(cfg)))
		}
	}}, images
}

// fullSweepHint is the failure message of a check whose run keys past the push sweep
// run only with SYNNAX_TEST_FULL_SWEEP=true.
const fullSweepHint = "to rerun a run key past the push sweep, set " +
	"SYNNAX_TEST_FULL_SWEEP=true"

var _ = Describe("Delete crash check, intents", func() {
	It("Should open and delete again after a crash in a Delete of a channel with no "+
		"data", func(ctx SpecContext) {
		var failures []string
		for runKey := range uint64(Sweep(12, 48)) {
			disk := MustSucceed(fault.New(fault.Config{}))
			db := MustSucceed(cesium.Open(ctx, "", cesium.WithFS(disk)))
			idx, empty := cesium.ChannelKey(1), cesium.ChannelKey(2)
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: empty, IsIndex: true, DataType: telem.TimestampT},
			)).To(Succeed())
			Expect(commitFrame(ctx, db, 10*telem.SecondTS, telem.UnaryFrame(
				idx,
				telem.NewSeriesSecondsTSV(10, 11, 12),
			))).To(Succeed())
			Expect(db.Close(ctx)).To(Succeed())
			syncAll(disk, "")
			armed := &atomic.Bool{}
			wrapped, images := crashImages(disk, armed, fault.CrashConfig{
				RunKey:            runKey,
				EntrySurvivalRate: 0.5,
				DataSurvivalRate:  0.5,
			})
			db = MustSucceed(cesium.Open(ctx, "", cesium.WithFS(wrapped)))
			armed.Store(true)
			Expect(db.Delete([]cesium.ChannelKey{empty})).To(Succeed())
			// Close waits for the removal, so the images hold each of its steps.
			Expect(db.Close(ctx)).To(Succeed())
			armed.Store(false)
			Expect(*images).ToNot(BeEmpty())
			for i, image := range *images {
				re, err := cesium.Open(ctx, "", cesium.WithFS(image))
				if err == nil {
					err = re.Delete([]cesium.ChannelKey{empty})
				}
				if err == nil {
					if _, rErr := re.RetrieveChannel(ctx, empty); rErr == nil {
						err = errors.New("deleted channel still open")
					}
				}
				if err == nil {
					var fr cesium.Frame
					if fr, err = re.Read(ctx, telem.TimeRangeMax, idx); err == nil &&
						fr.Get(idx).Len() != 3 {
						err = errors.Newf("index holds %d samples", fr.Get(idx).Len())
					}
				}
				if re != nil {
					Expect(re.Close(ctx)).To(Succeed())
				}
				if err != nil {
					failures = append(failures, fmt.Sprintf(
						"run key %d, image %d: %v; files %v",
						runKey,
						i,
						err,
						fileNames(image),
					))
				}
			}
		}
		Expect(failures).To(BeEmpty(), fullSweepHint)
	})

	It("Should report no damaged intents after a crash in an append of them", func(
		ctx SpecContext,
	) {
		var failures []string
		for runKey := range uint64(Sweep(12, 48)) {
			disk := MustSucceed(fault.New(fault.Config{}))
			armed := &atomic.Bool{}
			wrapped, images := crashImages(disk, armed, fault.CrashConfig{
				RunKey:           runKey,
				DataSurvivalRate: 0.5,
			})
			db := MustSucceed(cesium.Open(ctx, "", cesium.WithFS(wrapped)))
			channels := make([]cesium.Channel, 512)
			keys := make([]cesium.ChannelKey, len(channels))
			for i := range channels {
				keys[i] = cesium.ChannelKey(1000 + i)
				channels[i] = cesium.Channel{
					Key:      keys[i],
					IsIndex:  true,
					DataType: telem.TimestampT,
				}
			}
			Expect(db.CreateChannel(ctx, channels...)).To(Succeed())
			// The iterator holds the removals, so no clear goes in the file. The first
			// batch ends 24 bytes before a block, so the second crosses it.
			iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Bounds:   telem.TimeRangeMax,
				Channels: keys,
			}))
			Expect(db.Delete(keys[:508])).To(Succeed())
			armed.Store(true)
			Expect(db.Delete(keys[508:])).To(Succeed())
			armed.Store(false)
			Expect(iter.Close()).To(Succeed())
			Expect(db.Close(ctx)).To(Succeed())
			Expect(*images).ToNot(BeEmpty())
			for i, image := range *images {
				var damaged []error
				re := MustSucceed(cesium.Open(
					ctx,
					"",
					cesium.WithFS(image),
					cesium.WithErrorHandler(func(err error) {
						if errors.Is(err, cesium.ErrDeletesDamaged) {
							damaged = append(damaged, err)
						}
					}),
				))
				Expect(re.Close(ctx)).To(Succeed())
				if len(damaged) > 0 {
					failures = append(failures, fmt.Sprintf(
						"run key %d, image %d: %v", runKey, i, damaged,
					))
				}
			}
		}
		Expect(failures).To(BeEmpty(), fullSweepHint)
	})
})

// fileNames returns the names of the files and directories of the root of image and of
// each directory in it.
func fileNames(image *fault.FS) []string {
	GinkgoHelper()
	var names []string
	for _, d := range MustSucceed(image.List("")) {
		names = append(names, d.Name())
		if d.IsDir() {
			for _, f := range MustSucceed(image.List(d.Name())) {
				names = append(names, d.Name()+"/"+f.Name())
			}
		}
	}
	return names
}
