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
	"math"
	"path"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Channel", Ordered, func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, Ordered, func() {
			var (
				db *cesium.DB
				fs fs.FS
			)
			BeforeAll(func(ctx SpecContext) {
				ShouldNotLeakGoroutines()
				fs = openFS()
				db = mustOpenDBOnFS(ctx, fs)
			})

			Describe("Create", func() {
				DescribeTable(
					"Validation",
					func(ctx SpecContext, substring string, channels ...cesium.Channel) {
						// Fixed keys need a database that no other spec uses.
						fresh := mustOpenDBOnFS(ctx, openFS())
						Expect(
							fresh.CreateChannel(ctx, channels...),
						).To(MatchError(ContainSubstring(substring)))
					},
					Entry("ChannelKey has no datatype",
						"data_type: required",
						cesium.Channel{Key: 9990, IsIndex: true},
						cesium.Channel{Key: 9991, Index: 9990},
					),
					Entry(
						"ChannelKey key already exists",
						"channel <9992>: cannot create the channel because it already exists",
						cesium.Channel{
							Key:      9992,
							DataType: telem.TimestampT,
							IsIndex:  true,
						},
						cesium.Channel{
							Key:      9992,
							DataType: telem.TimestampT,
							IsIndex:  true,
						},
					),
					Entry(
						"ChannelKey IsIndex - Non Int64 Series Variant",
						"data_type: index channel must be of type timestamp",
						cesium.Channel{
							Key:      9993,
							IsIndex:  true,
							DataType: telem.Float32T,
						},
					),
					Entry(
						"ChannelKey IsIndex - LocalIndex non-zero",
						"index: index channel cannot be indexed by another channel",
						cesium.Channel{
							Key:      9995,
							IsIndex:  true,
							DataType: telem.TimestampT,
						},
						cesium.Channel{
							Key:      9996,
							IsIndex:  true,
							Index:    9995,
							DataType: telem.TimestampT,
						},
					),
					Entry(
						"ChannelKey has index - LocalIndex does not exist",
						"index: channel <9994>: channel not found",
						cesium.Channel{
							Key:      9997,
							Index:    9994,
							DataType: telem.Float64T,
						},
					),
					Entry(
						"ChannelKey has no index",
						"index: non-indexed channel must have an index",
						cesium.Channel{
							Key:      9998,
							DataType: telem.Float32T,
						},
					),
					Entry(
						"ChannelKey has index - provided index key is not an indexed channel",
						"index: channel <9981>: not an index",
						cesium.Channel{
							Key:      9980,
							DataType: telem.TimestampT,
							IsIndex:  true,
						},
						cesium.Channel{
							Key:      9981,
							DataType: telem.Float64T,
							Index:    9980,
						},
						cesium.Channel{
							Key:      9982,
							Index:    9981,
							DataType: telem.Float32T,
						},
					),
				)
				Describe("DB Closed", func() {
					It("Should not allow creating a channel", func(ctx SpecContext) {
						sub := MustSucceed(fs.Sub("closed-fs"))
						key := cesium.ChannelKey(1)
						subDB := openDBOnFS(ctx, sub)
						Expect(subDB.Close(ctx)).To(Succeed())
						Expect(subDB.CreateChannel(
							ctx,
							cesium.Channel{
								Key:      key,
								DataType: telem.TimestampT,
								IsIndex:  true,
							},
						)).To(MatchError(cesium.ErrDBClosed))

						Expect(fs.Remove("closed-fs")).To(Succeed())
					})
					It("Should not allow retrieving channels", func(ctx SpecContext) {
						sub := MustSucceed(fs.Sub("closed-fs"))
						key := cesium.ChannelKey(1)
						subDB := openDBOnFS(ctx, sub)
						Expect(subDB.CreateChannel(ctx, cesium.Channel{
							Key:      key,
							IsIndex:  true,
							DataType: telem.TimestampT,
						})).To(Succeed())
						Expect(subDB.Close(ctx)).To(Succeed())

						Expect(subDB.RetrieveChannel(ctx, key)).Error().
							To(MatchError(cesium.ErrDBClosed))
						Expect(subDB.RetrieveChannels(ctx, key)).
							Error().To(MatchError(cesium.ErrDBClosed))
						Expect(fs.Remove("closed-fs")).To(Succeed())
					})
				})
			})

			Describe("Retrieve", func() {
				var k1, k2, k3 cesium.ChannelKey
				BeforeEach(func(ctx SpecContext) {
					k1, k2, k3 = GenerateChannelKey(), GenerateChannelKey(), GenerateChannelKey()
					Expect(db.CreateChannel(ctx, []cesium.Channel{
						{
							Key:      k1,
							DataType: telem.TimestampT,
							IsIndex:  true,
						},
						{Key: k2, DataType: telem.Uint32T, Index: k1},
						{Key: k3, DataType: telem.Int8T, Index: k1},
					}...)).To(Succeed())
				})
				It("Should retrieve multiple channels", func(ctx SpecContext) {
					chs := MustSucceed(db.RetrieveChannels(ctx, k1, k2, k3))
					Expect(chs).To(HaveLen(3))
					Expect(chs[0].Key).To(Equal(k1))
					Expect(chs[1].Key).To(Equal(k2))
					Expect(chs[2].Key).To(Equal(k3))
				})
				It("Should fail if one retrieval fails", func(ctx SpecContext) {
					chs, err := db.RetrieveChannels(ctx, k1, k2, math.MaxUint32)
					Expect(chs).To(BeEmpty())
					Expect(err).To(MatchError(cesium.ErrChannelNotFound))
				})
			})

			Describe("Variable Channel Lifecycle", func() {
				It(
					"Should create and retrieve a variable channel",
					func(ctx SpecContext) {
						var (
							idx  = GenerateChannelKey()
							data = GenerateChannelKey()
						)
						createWithIndex(ctx, db, idx, data, telem.StringT)
						ch := MustSucceed(db.RetrieveChannel(ctx, data))
						Expect(ch.DataType).To(Equal(telem.StringT))
					},
				)
				It("Should delete a variable channel", func(ctx SpecContext) {
					var (
						idx  = GenerateChannelKey()
						data = GenerateChannelKey()
					)
					createWithIndex(ctx, db, idx, data, telem.StringT)
					Expect(db.Delete([]cesium.ChannelKey{data})).To(Succeed())
					Expect(
						db.RetrieveChannel(ctx, data),
					).Error().
						To(MatchError(cesium.ErrChannelNotFound))
				})
			})
		})
	}
})

var _ = Describe("Channel after a crash", func() {
	index := cesium.Channel{Key: 1, IsIndex: true, DataType: telem.TimestampT}
	DescribeTable(
		"Should keep each channel that CreateChannel created",
		func(ctx SpecContext, crash fault.CrashConfig) {
			disk := MustSucceed(fault.New(fault.Config{}))
			db := mustOpenDBOnFS(ctx, disk)
			Expect(db.CreateChannel(
				ctx,
				index,
				cesium.Channel{Key: 2, Index: 1, DataType: telem.Float32T},
				cesium.Channel{Key: 3, Index: 1, DataType: telem.Int64T},
			)).To(Succeed())
			created := MustSucceed(db.RetrieveChannels(ctx, 1, 2, 3))
			recovered := mustOpenDBOnFS(ctx, MustSucceed(disk.Crash(crash)))
			Expect(recovered.RetrieveChannels(ctx, 1, 2, 3)).To(Equal(created))
		},
		Entry(
			"when the crash keeps no change that is not durable",
			fault.CrashConfig{},
		),
		Entry(
			"when the crash keeps each directory entry but no data that is not durable",
			fault.CrashConfig{EntrySurvivalRate: 1},
		),
	)
	It(
		"Should make an index durable before a channel that names it",
		func(ctx SpecContext) {
			disk := MustSucceed(fault.New(fault.Config{}))
			var (
				armed atomic.Bool
				// image is the disk after a crash at the first root sync of the create.
				image *fault.FS
			)
			db := mustOpenDBOnFS(ctx, rootSyncFS{
				FS:    disk,
				syncs: &atomic.Int32{},
				synced: func(dir string) {
					if dir == "" && armed.Load() && image == nil {
						image = MustSucceed(disk.Crash(fault.CrashConfig{}))
					}
				},
			})
			armed.Store(true)
			Expect(db.CreateChannel(
				ctx,
				index,
				cesium.Channel{Key: 2, Index: 1, DataType: telem.Float32T},
			)).To(Succeed())
			recovered := mustOpenDBOnFS(ctx, image)
			Expect(recovered.RetrieveChannel(ctx, 1)).
				To(Equal(MustSucceed(db.RetrieveChannel(ctx, 1))))
			Expect(recovered.RetrieveChannel(ctx, 2)).Error().
				To(MatchError(cesium.ErrChannelNotFound))
		},
	)
	DescribeTable(
		"Should write no channel that names an index whose write fails",
		func(ctx SpecContext, failedSync int) {
			disk := MustSucceed(fault.New(fault.Config{}))
			var dataSynced atomic.Bool
			db := mustOpenDBOnFS(ctx, rootSyncFS{
				FS:    disk,
				syncs: &atomic.Int32{},
				synced: func(dir string) {
					if dir == "2" {
						dataSynced.Store(true)
					}
				},
			})
			Expect(disk.Arm(fault.Config{SyncErrorAt: uint64(failedSync)})).
				To(Succeed())
			Expect(db.CreateChannel(
				ctx,
				index,
				cesium.Channel{Key: 2, Index: 1, DataType: telem.Float32T},
			)).To(MatchError(syscall.EIO))
			Expect(dataSynced.Load()).To(BeFalse())
		},
		Entry("at the sync of its metadata file", 1),
		Entry("at the sync of the root after it", 3),
	)
	It("Should keep the channels created before one that fails", func(ctx SpecContext) {
		disk := MustSucceed(fault.New(fault.Config{}))
		db := mustOpenDBOnFS(ctx, disk)
		Expect(db.CreateChannel(ctx, index, index)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("already exists")),
		))
		created := MustSucceed(db.RetrieveChannel(ctx, 1))
		recovered := mustOpenDBOnFS(ctx, MustSucceed(disk.Crash(fault.CrashConfig{})))
		Expect(recovered.RetrieveChannel(ctx, 1)).To(Equal(created))
	})
	// indexChannels returns n index channels with the keys 1 to n.
	indexChannels := func(n int) []cesium.Channel {
		channels := make([]cesium.Channel, n)
		for i := range channels {
			channels[i] = cesium.Channel{
				Key:      cesium.ChannelKey(i + 1),
				IsIndex:  true,
				DataType: telem.TimestampT,
			}
		}
		return channels
	}
	It("Should keep each channel of a create of many channels", func(ctx SpecContext) {
		disk := MustSucceed(fault.New(fault.Config{}))
		db := mustOpenDBOnFS(ctx, disk)
		channels := indexChannels(300)
		Expect(db.CreateChannel(ctx, channels...)).To(Succeed())
		keys := lo.Map(channels, func(c cesium.Channel, _ int) cesium.ChannelKey {
			return c.Key
		})
		created := MustSucceed(db.RetrieveChannels(ctx, keys...))
		recovered := mustOpenDBOnFS(ctx, MustSucceed(disk.Crash(fault.CrashConfig{})))
		Expect(recovered.RetrieveChannels(ctx, keys...)).To(Equal(created))
	})
	It(
		"Should keep only the channels before the first whose write fails",
		func(ctx SpecContext) {
			disk := MustSucceed(fault.New(fault.Config{SyncErrorAt: 21}))
			db := mustOpenDBOnFS(ctx, disk)
			channels := indexChannels(20)
			Expect(db.CreateChannel(ctx, channels...)).To(MatchError(syscall.EIO))
			var created []cesium.Channel
			for _, c := range channels {
				if ch, err := db.RetrieveChannel(ctx, c.Key); err == nil {
					created = append(created, ch)
				}
			}
			Expect(len(created)).To(BeNumerically("<", len(channels)))
			recovered := mustOpenDBOnFS(
				ctx,
				MustSucceed(disk.Crash(fault.CrashConfig{})),
			)
			for i, c := range channels {
				if i < len(created) {
					Expect(created[i].Key).To(Equal(c.Key))
					Expect(recovered.RetrieveChannel(ctx, c.Key)).To(Equal(created[i]))
					continue
				}
				Expect(recovered.RetrieveChannel(ctx, c.Key)).Error().
					To(MatchError(cesium.ErrChannelNotFound))
			}
		},
	)
})

// rootSyncFS counts the syncs of the root directory of the file system that it wraps.
// It calls synced, when it is not nil, with the path of each directory that it syncs,
// after the sync.
type rootSyncFS struct {
	fs.FS
	dir    string
	syncs  *atomic.Int32
	synced func(dir string)
}

func (f rootSyncFS) Sub(name string) (fs.FS, error) {
	sub, err := f.FS.Sub(name)
	f.FS, f.dir = sub, path.Join(f.dir, name)
	return f, err
}

func (f rootSyncFS) SyncDir(name string) error {
	dir := path.Join(f.dir, name)
	if dir == "" {
		f.syncs.Add(1)
	}
	err := f.FS.SyncDir(name)
	if f.synced != nil {
		f.synced(dir)
	}
	return err
}

var _ = Describe("Channel root sync", func() {
	index := cesium.Channel{Key: 1, IsIndex: true, DataType: telem.TimestampT}
	DescribeTable(
		"Should sync the root when CreateChannel creates a channel",
		func(ctx SpecContext, result types.GomegaMatcher, syncs int, ch ...cesium.Channel) {
			counted := &atomic.Int32{}
			db := mustOpenDBOnFS(ctx, rootSyncFS{FS: fs.NewMem(), syncs: counted})
			before := counted.Load()
			Expect(db.CreateChannel(ctx, ch...)).To(result)
			Expect(counted.Load() - before).To(BeEquivalentTo(syncs))
		},
		Entry("and not for no channels", Succeed(), 0),
		Entry(
			"and not for a first channel that fails",
			MatchError(validate.ErrValidation),
			0,
			cesium.Channel{Key: 2, DataType: telem.Float32T},
		),
		Entry(
			"once for channels that name no index of the call",
			Succeed(),
			1,
			index,
			cesium.Channel{Key: 2, IsIndex: true, DataType: telem.TimestampT},
		),
		Entry(
			"twice for an index and a channel that names it",
			Succeed(),
			2,
			index,
			cesium.Channel{Key: 2, Index: 1, DataType: telem.Float32T},
			cesium.Channel{Key: 3, Index: 1, DataType: telem.Int64T},
		),
		Entry(
			"once for the channels before one that fails",
			MatchError(validate.ErrValidation),
			1,
			index,
			index,
		),
	)
})

// syncHold holds each file sync from its arm until its release. With dirs, it holds
// only the syncs of the files below a directory named in dirs.
type syncHold struct {
	armed   atomic.Bool
	once    sync.Once
	dirs    []string
	held    chan struct{}
	release chan struct{}
}

// holds reports whether h holds the syncs of the file at name.
func (h *syncHold) holds(name string) bool {
	return len(h.dirs) == 0 || slices.ContainsFunc(
		strings.Split(name, "/"),
		func(dir string) bool { return slices.Contains(h.dirs, dir) },
	)
}

func (h *syncHold) wait() {
	if !h.armed.Load() {
		return
	}
	h.once.Do(func() { close(h.held) })
	<-h.release
}

type holdSyncFile struct {
	fs.File
	h *syncHold
}

func (f holdSyncFile) Sync() error {
	f.h.wait()
	return f.File.Sync()
}

// holdSyncFS holds every file sync of the file system that it wraps with h.
type holdSyncFS struct {
	fs.FS
	h   *syncHold
	dir string
}

func (f holdSyncFS) Sub(name string) (fs.FS, error) {
	sub, err := f.FS.Sub(name)
	return holdSyncFS{FS: sub, h: f.h, dir: path.Join(f.dir, name)}, err
}

func (f holdSyncFS) Open(name string, flag int) (fs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	if !f.h.holds(path.Join(f.dir, name)) {
		return file, nil
	}
	return holdSyncFile{File: file, h: f.h}, nil
}

// holdChannelSyncFS holds the syncs of the channel files of the file system that it
// wraps with h, so a call that syncs the pointer log does not wait for the hold.
type holdChannelSyncFS struct {
	fs.FS
	h *syncHold
}

func (f holdChannelSyncFS) Sub(name string) (fs.FS, error) {
	sub, err := f.FS.Sub(name)
	return holdChannelSyncFS{FS: sub, h: f.h}, err
}

func (f holdChannelSyncFS) Open(name string, flag int) (fs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || path.Base(name) != "channel" {
		return file, err
	}
	return holdSyncFile{File: file, h: f.h}, nil
}

var _ = Describe("Channel create", func() {
	It("Should open a created channel with no read of the metadata that it wrote",
		func(ctx SpecContext) {
			bad := &badMetaRead{dir: "1", bytes: []byte("{")}
			db := mustOpenDBOnFS(ctx, bad.wrap(fs.NewMem()))
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{Key: 1, IsIndex: true, DataType: telem.TimestampT},
			)).To(Succeed())
			Expect(bad.done.Load()).To(BeFalse())
			Expect(db.RetrieveChannel(ctx, 1)).To(HaveField("IsIndex", BeTrue()))
		})

	It("Should serve other calls while it syncs its files", func(ctx SpecContext) {
		h := &syncHold{held: make(chan struct{}), release: make(chan struct{})}
		disk := MustSucceed(fault.New(fault.Config{}))
		db := mustOpenDBOnFS(ctx, holdChannelSyncFS{FS: disk, h: h})
		// Cleanups run last first, so a failed spec releases the hold before it closes
		// db, which waits for the held create.
		release := sync.OnceFunc(func() { close(h.release) })
		DeferCleanup(release)
		index := cesium.Channel{Key: 1, IsIndex: true, DataType: telem.TimestampT}
		data := cesium.Channel{Key: 2, Index: 1, DataType: telem.Float32T}
		Expect(db.CreateChannel(ctx, index)).To(Succeed())
		h.armed.Store(true)
		created := make(chan error, 1)
		go func() { created <- db.CreateChannel(ctx, data) }()
		Eventually(h.held).Should(BeClosed())
		retrieved := make(chan error, 1)
		go func() {
			_, err := db.RetrieveChannel(ctx, index.Key)
			retrieved <- err
		}()
		Eventually(retrieved).Should(Receive(BeNil()))
		Expect(db.RetrieveChannel(ctx, data.Key)).Error().
			To(MatchError(cesium.ErrChannelNotFound))
		again := make(chan error, 1)
		go func() { again <- db.CreateChannel(ctx, data) }()
		Eventually(again).Should(Receive(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("already exists")),
		)))
		release()
		Eventually(created).Should(Receive(BeNil()))
		Expect(db.RetrieveChannel(ctx, data.Key)).To(HaveField("Index", index.Key))
	})
	It("Should fail a create whose index goes while it syncs", func(ctx SpecContext) {
		h := &syncHold{held: make(chan struct{}), release: make(chan struct{})}
		disk := MustSucceed(fault.New(fault.Config{}))
		db := mustOpenDBOnFS(ctx, holdChannelSyncFS{FS: disk, h: h})
		// Cleanups run last first, so a failed spec releases the hold before it closes
		// db, which waits for the held create.
		release := sync.OnceFunc(func() { close(h.release) })
		DeferCleanup(release)
		index := cesium.Channel{Key: 1, IsIndex: true, DataType: telem.TimestampT}
		Expect(db.CreateChannel(ctx, index)).To(Succeed())
		h.armed.Store(true)
		created := make(chan error, 1)
		go func() {
			created <- db.CreateChannel(
				ctx,
				cesium.Channel{Key: 2, Index: 1, DataType: telem.Float32T},
			)
		}()
		Eventually(h.held).Should(BeClosed())
		Expect(db.Delete([]cesium.ChannelKey{index.Key})).To(Succeed())
		release()
		Eventually(created).Should(Receive(MatchError(cesium.ErrChannelNotFound)))
		Expect(disk.Exists("2")).To(BeFalse())
		// An empty directory of the deleted index would stop this Open.
		image := MustSucceed(disk.Crash(fault.CrashConfig{EntrySurvivalRate: 1}))
		reopened := mustOpenDBOnFS(ctx, image)
		Expect(reopened.RetrieveChannel(ctx, 2)).Error().
			To(MatchError(cesium.ErrChannelNotFound))
	})
	It(
		"Should make Close wait for a create that syncs its files",
		func(ctx SpecContext) {
			h := &syncHold{held: make(chan struct{}), release: make(chan struct{})}
			disk := MustSucceed(fault.New(fault.Config{}))
			db := openDBOnFS(ctx, holdChannelSyncFS{FS: disk, h: h})
			release := sync.OnceFunc(func() { close(h.release) })
			DeferCleanup(release)
			h.armed.Store(true)
			created := make(chan error, 1)
			go func() {
				created <- db.CreateChannel(
					ctx,
					cesium.Channel{Key: 1, IsIndex: true, DataType: telem.TimestampT},
				)
			}()
			Eventually(h.held).Should(BeClosed())
			closed := make(chan error, 1)
			go func() { closed <- db.Close(ctx) }()
			Consistently(closed, 100*time.Millisecond).ShouldNot(Receive())
			release()
			Eventually(created).Should(Receive(MatchError(cesium.ErrDBClosed)))
			Eventually(closed).Should(Receive(BeNil()))
			Expect(disk.Exists("1")).To(BeFalse())
		},
	)
})
