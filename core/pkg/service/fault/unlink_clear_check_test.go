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
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	cesiumtestutil "github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/fault"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var (
	errUnlinkSync   = errors.New("check: sync fault")
	errUnlinkRemove = errors.New("check: remove fault")
)

// unlinkFaultFS fails each SyncDir of a channel directory while dirs is set, and each
// Remove of a segment file whose name starts with prefix while removes is set.
type unlinkFaultFS struct {
	xfs.FS
	prefix        string
	dirs, removes *atomic.Bool
}

func (f unlinkFaultFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	f.FS = sub
	return f, nil
}

func (f unlinkFaultFS) SyncDir(name string) error {
	if f.dirs.Load() && name != "" {
		return errUnlinkSync
	}
	return f.FS.SyncDir(name)
}

func (f unlinkFaultFS) Remove(name string) error {
	if f.removes.Load() && strings.HasPrefix(name, f.prefix) &&
		strings.HasSuffix(name, ".seg") {
		return errUnlinkRemove
	}
	return f.FS.Remove(name)
}

var _ = Describe("Check: a failed unlink of a dead segment across starts", func() {
	It("Should raise a storage fault, keep it with the new description while the "+
		"next start fails the clean again, and clear it at a start whose orphan "+
		"pass removes the file", func(ctx SpecContext) {
		const other, idx, data cesium.ChannelKey = 1, 2, 3
		takenBack := fmt.Sprintf("storage_fault/samples_taken_back/%d", data)
		store := openStore(ctx)
		// faults returns the keys of the storage fault statuses that name data, but for
		// the status of the samples that the failed sync took back.
		faults := func() []string {
			GinkgoHelper()
			var all []status.Status[any]
			Expect(store.statuses.NewRetrieve[any]().
				Entries(&all).
				Exec(ctx, store.db)).To(Succeed())
			var keys []string
			for _, st := range all {
				if strings.HasPrefix(st.Key, "storage_fault/") &&
					st.Key != takenBack &&
					strings.Contains(
						st.Description,
						fmt.Sprintf("of channel %d", data),
					) {
					keys = append(keys, st.Key)
				}
			}
			return keys
		}
		// described returns the description of the status of key.
		described := func(key string) (string, error) {
			var st status.Status[any]
			err := store.statuses.NewRetrieve[any]().
				Where(status.MatchKeys[any](key)).
				Entry(&st).
				Exec(ctx, store.db)
			return st.Description, err
		}
		// segs returns the number of segment files of data in fs.
		segs := func(fs xfs.FS) int {
			GinkgoHelper()
			n := 0
			for _, info := range MustSucceed(fs.List(strconv.Itoa(int(data)))) {
				if strings.HasSuffix(info.Name(), ".seg") {
					n++
				}
			}
			return n
		}
		// id is the identity of the database, from the open that made it.
		var id uint64
		// open starts a fault reporter and a DB on fs, binds the reporter once the DB
		// runs, as the Core does, and returns the DB and a stop of both.
		open := func(fs xfs.FS) (*cesium.DB, func()) {
			GinkgoHelper()
			reporter := fault.New(fault.Config{})
			stopReporter := StartRun(reporter.Run)
			db := MustSucceed(cesium.Open(
				ctx,
				"",
				cesium.WithFS(fs),
				cesium.WithPointerLog(),
				cesium.WithLogFileSize(8<<20),
				cesium.WithErrorHandler(reporter.Handle),
				cesium.WithIdentity(id),
			))
			id = db.Identity().DB
			stopDB := StartRun(db.Run)
			reporter.Bind(store.db, store.statuses)
			return db, func() {
				stopDB()
				Expect(db.Close(ctx)).To(Succeed())
				stopReporter()
			}
		}
		mem := xfs.NewMem()
		dirs, removes := new(atomic.Bool), new(atomic.Bool)
		removes.Store(true)
		faulty := unlinkFaultFS{
			FS:      mem,
			prefix:  fmt.Sprintf("%d/", data),
			dirs:    dirs,
			removes: removes,
		}
		db, stop := open(faulty)
		clean := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{other},
			Clock:    other,
			Start:    telem.SecondTS,
			Types: cesiumtestutil.Types(cesiumtestutil.Channel{
				Key:      other,
				IsIndex:  true,
				DataType: telem.TimestampT,
			}),
		}))
		write := func(s telem.TimeStamp) {
			GinkgoHelper()
			MustSucceed2(clean.Write(
				ctx, telem.UnaryFrame(other, telem.NewSeriesSecondsTSV(s)), nil,
			))
			MustSucceed2(clean.Commit(ctx, nil))
			Expect(clean.Sync(ctx)).To(Succeed())
		}
		write(1)
		keys := []cesium.ChannelKey{idx, data}
		types := cesiumtestutil.Types(
			cesiumtestutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			cesiumtestutil.Channel{Key: data, Index: idx, DataType: telem.Int64T},
		)
		faulted := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    idx,
			Start:    telem.SecondTS,
			Types:    types,
		}))
		MustSucceed2(faulted.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(1),
			telem.NewSeriesV[int64](1),
		}), nil))
		MustSucceed2(faulted.Commit(ctx, nil))
		// A failed directory sync discards the new segments of faulted as dead
		// segments. The next durable entry covers their record, and a reap fails to
		// unlink the file of data's segment.
		dirs.Store(true)
		Expect(faulted.Sync(ctx)).To(MatchError(errUnlinkSync))
		dirs.Store(false)
		write(2)
		Eventually(faults).ShouldNot(BeEmpty())
		raised := faults()
		// The failed sync took back the commit of data, and its status stays until a
		// user deletes it.
		Eventually(described).WithArguments(takenBack).
			Should(ContainSubstring(fmt.Sprintf("of channel %d", data)))
		Expect(faulted.Close(ctx)).To(MatchError(errUnlinkSync))
		// A live segment keeps the directory of data, so that each orphan pass must
		// unlink the file of the dead segment alone.
		live := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    idx,
			Start:    10 * telem.SecondTS,
			Types:    types,
		}))
		MustSucceed2(live.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(10),
			telem.NewSeriesV[int64](10),
		}), nil))
		MustSucceed2(live.Commit(ctx, nil))
		Expect(live.Sync(ctx)).To(Succeed())
		Expect(live.Close(ctx)).To(Succeed())
		Expect(clean.Close(ctx)).To(Succeed())
		stop()
		Expect(segs(mem)).To(Equal(2))

		// The next start, whose orphan pass fails to remove the file again.
		_, stop = open(faulty)
		for _, key := range raised {
			Eventually(described).WithArguments(key).
				Should(ContainSubstring("the orphan pass failed"), "status %s", key)
		}
		stop()
		Expect(segs(mem)).To(Equal(2))

		// The start after, with a working disk.
		_, stop = open(mem)
		DeferCleanup(stop)
		Eventually(segs).WithArguments(mem).Should(Equal(1))
		for _, key := range raised {
			Eventually(func() error {
				_, err := described(key)
				return err
			}).Should(MatchError(query.ErrNotFound), "status %s", key)
		}
		Expect(described(takenBack)).To(
			ContainSubstring(fmt.Sprintf("of channel %d", data)),
		)
	})
})
