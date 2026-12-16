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
	"context"
	"fmt"
	"sync"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// deleteCrashes are the crashes that each step of a delete takes: one that keeps
// nothing that is not durable, one that keeps all of it, and unordered and ordered
// entries that each keep a part.
var deleteCrashes = func() []fault.CrashConfig {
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

// deleteImage is a crash image of a disk at one step of a delete.
type deleteImage struct {
	disk *fault.FS
	// gone holds the keys whose Delete returned before the step.
	gone set.Set[cesium.ChannelKey]
	// deleting holds the keys of a Delete that had not returned at the step.
	deleting set.Set[cesium.ChannelKey]
	step     string
}

// imager takes a crash image of disk for each of deleteCrashes after each write, sync,
// and remove while armed.
type imager struct {
	disk   *fault.FS
	gone   set.Set[cesium.ChannelKey]
	err    error
	images []deleteImage
	// deleting holds the keys of the Delete in progress.
	deleting set.Set[cesium.ChannelKey]
	mu       sync.Mutex
	armed    atomic.Bool
}

func (m *imager) take(step string) {
	if !m.armed.Load() {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, cfg := range deleteCrashes {
		image, err := m.disk.Crash(cfg)
		if err != nil {
			m.err = errors.Join(m.err, err)
			continue
		}
		m.images = append(m.images, deleteImage{
			disk:     image,
			gone:     m.gone.Copy(),
			deleting: m.deleting.Copy(),
			step:     fmt.Sprintf("%s, crash %d", step, i),
		})
	}
}

func (m *imager) deleted(keys []cesium.ChannelKey, returned bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if returned {
		m.deleting = set.New[cesium.ChannelKey]()
		m.gone.Add(keys...)
		return
	}
	m.deleting = set.New(keys...)
}

// imageFS calls its imager after each Remove, and after each WriteAt and Sync of the
// delete intents, in each directory.
type imageFS struct {
	xfs.FS
	m *imager
}

func (f imageFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return imageFS{FS: sub, m: f.m}, nil
}

func (f imageFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || name != "delete-intents" {
		return file, err
	}
	return imageFile{File: file, m: f.m}, nil
}

func (f imageFS) Remove(name string) error {
	err := f.FS.Remove(name)
	f.m.take("remove of " + name)
	return err
}

type imageFile struct {
	xfs.File
	m *imager
}

func (f imageFile) WriteAt(p []byte, off int64) (int, error) {
	n, err := f.File.WriteAt(p, off)
	f.m.take("write of the delete intents")
	return n, err
}

func (f imageFile) Sync() error {
	err := f.File.Sync()
	f.m.take("sync of the delete intents")
	return err
}

var _ = Describe("Delete crashes", func() {
	var (
		disk *fault.FS
		m    *imager
		db   *cesium.DB
		stop func()
	)
	BeforeEach(func(ctx SpecContext) {
		disk = MustSucceed(fault.New(fault.Config{}))
		m = &imager{
			disk:     disk,
			gone:     set.New[cesium.ChannelKey](),
			deleting: set.New[cesium.ChannelKey](),
		}
		db = openDBOnFS(ctx, imageFS{FS: disk, m: m})
		stop = StartRun(db.Run)
	})
	// createPair creates an index and a data channel on it, with 3 samples each, and
	// makes the disk durable.
	createPair := func(ctx SpecContext) (index, data cesium.ChannelKey) {
		GinkgoHelper()
		index, data = GenerateChannelKey(), GenerateChannelKey()
		Expect(db.CreateChannel(ctx, cesium.Channel{
			Key:      index,
			IsIndex:  true,
			DataType: telem.TimestampT,
		})).To(Succeed())
		Expect(db.CreateChannel(ctx, cesium.Channel{
			Key:      data,
			Index:    index,
			DataType: telem.Int64T,
		})).To(Succeed())
		keys := []cesium.ChannelKey{index, data}
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    index,
			Start:    telem.SecondTS,
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[int64](1, 2, 3),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		disk.Writeback()
		m.armed.Store(true)
		return index, data
	}
	// remove deletes keys while an iterator holds them, so that no removal starts
	// before Delete returns. It returns the close of the iterator.
	remove := func(keys ...cesium.ChannelKey) func() {
		GinkgoHelper()
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: keys,
		}))
		m.deleted(keys, false)
		Expect(db.Delete(keys)).To(Succeed())
		m.deleted(keys, true)
		m.take("return of Delete")
		return func() {
			GinkgoHelper()
			Expect(iter.Close()).To(Succeed())
		}
	}
	// closeDB closes db once the directories of keys are gone, so that Close waits for
	// the clears of their intents, and takes the last image.
	closeDB := func(ctx context.Context, keys ...cesium.ChannelKey) {
		GinkgoHelper()
		for _, key := range keys {
			Eventually(disk.Exists).
				WithArguments(channelKeyToPath(key)).
				Should(BeFalse())
		}
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		m.take("Close")
	}
	// expectChannel expects the image db to hold no channel key whose Delete returned,
	// and every 3 samples of each other channel, which only a Delete in progress can
	// take.
	expectChannel := func(
		ctx SpecContext,
		db *cesium.DB,
		img deleteImage,
		key cesium.ChannelKey,
	) {
		GinkgoHelper()
		_, err := db.RetrieveChannel(ctx, key)
		if img.gone.Contains(key) {
			Expect(err).To(
				MatchError(cesium.ErrChannelNotFound),
				"channel %d is back after a crash at the %s",
				key,
				img.step,
			)
			return
		}
		if err != nil && img.deleting.Contains(key) {
			Expect(err).To(MatchError(cesium.ErrChannelNotFound))
			return
		}
		Expect(err).ToNot(HaveOccurred(), "crash at the %s", img.step)
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, key))
		Expect(fr.Get(key).Len()).To(
			Equal(int64(3)),
			"channel %d after a crash at the %s",
			key,
			img.step,
		)
	}
	// verify opens each image twice, so that the second open follows the removals of
	// the first, and expects each of keys as expectChannel does.
	verify := func(ctx SpecContext, keys ...cesium.ChannelKey) {
		GinkgoHelper()
		Expect(m.err).ToNot(HaveOccurred())
		Expect(m.images).ToNot(BeEmpty())
		for _, img := range m.images {
			for range 2 {
				var (
					mu     sync.Mutex
					failed []error
				)
				imageDB, err := cesium.Open(
					ctx,
					"",
					cesium.WithFS(img.disk),
					cesium.WithInstrumentation(PanicLogger()),
					cesium.WithErrorHandler(func(err error) {
						mu.Lock()
						defer mu.Unlock()
						failed = append(failed, err)
					}),
				)
				Expect(err).ToNot(HaveOccurred(), "crash at the %s", img.step)
				for _, key := range keys {
					expectChannel(ctx, imageDB, img, key)
				}
				Expect(imageDB.Close(ctx)).To(Succeed())
				mu.Lock()
				Expect(failed).To(BeEmpty(), "crash at the %s", img.step)
				mu.Unlock()
			}
		}
	}

	It("Should never load a data channel again once its Delete returns, at a crash at "+
		"any step of its removal, and keep its index", func(ctx SpecContext) {
		index, data := createPair(ctx)
		remove(data)()
		closeDB(ctx, data)
		verify(ctx, index, data)
	})

	It("Should never load a data channel or its index again once their Delete "+
		"returns, at a crash at any step of their removals", func(ctx SpecContext) {
		index, data := createPair(ctx)
		remove(index, data)()
		closeDB(ctx, index, data)
		verify(ctx, index, data)
	})

	It("Should load the data of a kept channel through its deleted index, and load "+
		"neither again once both are deleted, at a crash at any step",
		func(ctx SpecContext) {
			index, data := createPair(ctx)
			remove(index)()
			remove(data)()
			closeDB(ctx, index, data)
			verify(ctx, index, data)
		})

	It("Should never load a deleted channel again after a Close that starts no "+
		"removal, at a crash after it", func(ctx SpecContext) {
		index, data := createPair(ctx)
		release := remove(data)
		stop()
		Expect(db.Close(ctx)).To(MatchError(cesium.ErrOpen))
		release()
		Expect(db.Close(ctx)).To(Succeed())
		Expect(MustSucceed(disk.Exists(channelKeyToPath(data)))).To(BeTrue())
		m.take("Close")
		verify(ctx, index, data)
	})
})
