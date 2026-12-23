// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package fault_test

import (
	"context"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	cesiumtestutil "github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/fault"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var (
	errCheckSync   = errors.New("check: sync fault")
	errCheckRemove = errors.New("check: remove fault")
)

// removeFaultFS fails each SyncDir of a channel directory while dirs is set, and each
// Remove of a name that refuses accepts while removes is set.
type removeFaultFS struct {
	xfs.FS
	refuses       func(name string) bool
	dirs, removes *atomic.Bool
}

func (f removeFaultFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	f.FS = sub
	return f, nil
}

func (f removeFaultFS) SyncDir(name string) error {
	if f.dirs.Load() && name != "" {
		return errCheckSync
	}
	return f.FS.SyncDir(name)
}

func (f removeFaultFS) Remove(name string) error {
	if f.removes.Load() && f.refuses(name) {
		return errCheckRemove
	}
	return f.FS.Remove(name)
}

// openReported starts a fault reporter and a DB with the identity id on fs, binds the
// reporter to store once the DB runs, as the Core does, and returns the DB and a stop
// of both. It sets id to the identity of the DB.
func openReported(
	ctx context.Context,
	store statusStore,
	fs xfs.FS,
	id *uint64,
) (*cesium.DB, func()) {
	GinkgoHelper()
	reporter := fault.New(fault.Config{})
	stopReporter := StartRun(reporter.Run)
	db := MustSucceed(cesium.Open(
		ctx,
		"",
		cesium.WithFS(fs),
		cesium.WithLogFileSize(8<<20),
		cesium.WithErrorHandler(reporter.Handle),
		cesium.WithIdentity(*id),
	))
	*id = db.Identity().DB
	stopDB := StartRun(db.Run)
	reporter.Bind(store.db, store.statuses)
	return db, func() {
		stopDB()
		Expect(db.Close(ctx)).To(Succeed())
		stopReporter()
	}
}

// openSynced opens a writer on db of the index channel key, and returns it and a write
// that writes, commits, and syncs a sample at second s.
func openSynced(
	ctx context.Context,
	db *cesium.DB,
	key cesium.ChannelKey,
) (*cesium.Writer, func(s telem.TimeStamp)) {
	GinkgoHelper()
	w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
		Channels: []cesium.ChannelKey{key},
		Clock:    key,
		Start:    telem.SecondTS,
		Types: cesiumtestutil.Types(cesiumtestutil.Channel{
			Key:      key,
			IsIndex:  true,
			DataType: telem.TimestampT,
		}),
	}))
	return w, func(s telem.TimeStamp) {
		GinkgoHelper()
		MustSucceed2(w.Write(
			ctx, telem.UnaryFrame(key, telem.NewSeriesSecondsTSV(s)), nil,
		))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Sync(ctx)).To(Succeed())
	}
}

var _ = Describe("Check: a failed removal of the files of a channel whose samples "+
	"a failed sync took back", func() {
	It("Should keep a status while the files stay, and never call the channel "+
		"deleted", func(ctx SpecContext) {
		const other, idx, data cesium.ChannelKey = 1, 2, 3
		store := openStore(ctx)
		// faults returns the storage fault statuses, but for those of the samples that
		// the failed sync took back, which stay until a user deletes them. A later
		// clean fault replaces the text of the one status of its kind, so no status
		// has to name data.
		faults := func() []status.Status[any] {
			GinkgoHelper()
			var all []status.Status[any]
			Expect(store.statuses.NewRetrieve[any]().
				Entries(&all).
				Exec(ctx, store.db)).To(Succeed())
			var raised []status.Status[any]
			for _, st := range all {
				if strings.HasPrefix(st.Key, "storage_fault/") &&
					!strings.HasPrefix(st.Key, "storage_fault/samples_taken_back/") {
					raised = append(raised, st)
				}
			}
			return raised
		}
		// deleted returns the text of each fault status that calls a channel deleted.
		// The spec deletes no channel.
		deleted := func() []string {
			GinkgoHelper()
			var texts []string
			for _, st := range faults() {
				text := st.Message + ": " + st.Description
				if strings.Contains(text, "deleted channel") {
					texts = append(texts, text)
				}
			}
			return texts
		}
		// files returns the number of files in the directory of data in fs.
		files := func(fs xfs.FS) int {
			GinkgoHelper()
			infos, err := fs.List(strconv.Itoa(int(data)))
			if errors.Is(err, os.ErrNotExist) {
				return 0
			}
			Expect(err).ToNot(HaveOccurred())
			return len(infos)
		}
		var id uint64
		mem := xfs.NewMem()
		dirs, removes := new(atomic.Bool), new(atomic.Bool)
		removes.Store(true)
		dir := strconv.Itoa(int(data))
		faulty := removeFaultFS{
			FS: mem,
			refuses: func(name string) bool {
				return name == dir || strings.HasPrefix(name, dir+"/")
			},
			dirs:    dirs,
			removes: removes,
		}
		db, stop := openReported(ctx, store, faulty, &id)
		clean, write := openSynced(ctx, db, other)
		write(1)
		keys := []cesium.ChannelKey{idx, data}
		faulted := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    idx,
			Start:    telem.SecondTS,
			Types: cesiumtestutil.Types(
				cesiumtestutil.Channel{
					Key:      idx,
					IsIndex:  true,
					DataType: telem.TimestampT,
				},
				cesiumtestutil.Channel{Key: data, Index: idx, DataType: telem.Int64T},
			),
		}))
		MustSucceed2(faulted.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(1),
			telem.NewSeriesV[int64](1),
		}), nil))
		MustSucceed2(faulted.Commit(ctx, nil))
		// A failed directory sync takes back the only samples of data, so that no
		// segment of data stays. The unlink of the file of its dead segment fails.
		dirs.Store(true)
		Expect(faulted.Sync(ctx)).To(MatchError(errCheckSync))
		dirs.Store(false)
		write(2)
		Eventually(faults).ShouldNot(BeEmpty())
		Expect(deleted()).To(BeEmpty())
		Expect(faulted.Close(ctx)).To(MatchError(errCheckSync))
		Expect(clean.Close(ctx)).To(Succeed())
		stop()
		Expect(files(mem)).ToNot(BeZero())

		// The next start, whose removal of the files of data fails again.
		_, stop = openReported(ctx, store, faulty, &id)
		Eventually(faults).ShouldNot(BeEmpty())
		Consistently(deleted, 500*time.Millisecond).Should(BeEmpty())
		stop()
		Expect(files(mem)).ToNot(BeZero())
		Expect(faults()).ToNot(BeEmpty())

		// The start after, with a working disk, removes the files and clears each
		// status.
		_, stop = openReported(ctx, store, mem, &id)
		DeferCleanup(stop)
		Eventually(files).WithArguments(mem).Should(BeZero())
		Eventually(faults).Should(BeEmpty())
	})
})
