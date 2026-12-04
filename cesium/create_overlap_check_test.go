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
	"path"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/meta"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// stallSyncFS calls its stall before each Open, and sends on synced after each sync of
// the root directory, in each directory.
type stallSyncFS struct {
	xfs.FS
	s      *stall
	synced chan struct{}
	dir    string
}

func (f stallSyncFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return stallSyncFS{
		FS:     sub,
		s:      f.s,
		synced: f.synced,
		dir:    path.Join(f.dir, name),
	}, nil
}

func (f stallSyncFS) Open(name string, flag int) (xfs.File, error) {
	f.s.wait("open", name)
	return f.FS.Open(name, flag)
}

func (f stallSyncFS) SyncDir(name string) error {
	err := f.FS.SyncDir(name)
	if path.Join(f.dir, name) == "" {
		select {
		case f.synced <- struct{}{}:
		default:
		}
	}
	return err
}

var _ = Describe("Create and removal overlap", func() {
	It("Should open after a crash at a removal that syncs the root while a create "+
		"has its directory and no durable metadata", func(ctx SpecContext) {
		disk := MustSucceed(fault.New(fault.Config{}))
		s := newStall(func(op, name string) bool {
			return op == "open" && name == meta.File+".tmp"
		})
		DeferCleanup(s.release)
		synced := make(chan struct{}, 1)
		db := openDBOnFS(ctx, stallSyncFS{FS: disk, s: s, synced: synced})
		stop := GoRun(ctx, db.Run)
		deleted, created := GenerateChannelKey(), GenerateChannelKey()
		Expect(db.CreateChannel(ctx, cesium.Channel{
			Key:      deleted,
			IsIndex:  true,
			DataType: telem.TimestampT,
		})).To(Succeed())
		disk.Writeback()
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{deleted},
		}))
		Expect(db.Delete([]cesium.ChannelKey{deleted})).To(Succeed())
		s.armed.Store(true)
		creates := make(chan error, 1)
		go func() {
			creates <- db.CreateChannel(ctx, cesium.Channel{
				Key:      created,
				IsIndex:  true,
				DataType: telem.TimestampT,
			})
		}()
		Eventually(s.entered).Should(Receive())
		select {
		case <-synced:
		default:
		}
		Expect(iter.Close()).To(Succeed())
		Eventually(synced).Should(Receive())
		image := MustSucceed(disk.Crash(fault.CrashConfig{}))
		s.release()
		Eventually(creates).Should(Receive(BeNil()))
		Expect(stop()).To(Succeed())
		Expect(db.Close()).To(Succeed())

		imageDB, err := cesium.Open(
			ctx,
			"",
			cesium.WithFS(image),
			cesium.WithInstrumentation(PanicLogger()),
		)
		Expect(err).ToNot(HaveOccurred())
		Expect(imageDB.RetrieveChannel(ctx, deleted)).Error().
			To(MatchError(cesium.ErrChannelNotFound))
		// The create had not returned, so the channel is whole or absent.
		if ch, err := imageDB.RetrieveChannel(ctx, created); err == nil {
			Expect(ch.DataType).To(Equal(telem.TimestampT))
		} else {
			Expect(err).To(MatchError(cesium.ErrChannelNotFound))
		}
		Expect(imageDB.Close()).To(Succeed())
	})
})
