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
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/fault"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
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

var _ = Describe("Check: a failed unlink of a dead segment across a start", func() {
	It("Should raise a storage fault, then clear it at the next start, whose "+
		"orphan pass removes the file", func(ctx SpecContext) {
		const other, idx, data cesium.ChannelKey = 1, 2, 3
		node := testutil.NewNode(ctx)
		layer := MustOpenContext(svctestutil.OpenLayer(ctx, node))
		// faults returns the keys of the storage fault statuses that name data.
		faults := func() []string {
			GinkgoHelper()
			var all []status.Status[any]
			Expect(layer.Status.NewRetrieve[any]().
				Entries(&all).
				Exec(ctx, node.DB)).To(Succeed())
			var keys []string
			for _, st := range all {
				if strings.HasPrefix(st.Key, "storage_fault/") &&
					strings.Contains(
						st.Description,
						fmt.Sprintf("of channel %d", data),
					) {
					keys = append(keys, st.Key)
				}
			}
			return keys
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
		mem := xfs.NewMem()
		dirs, removes := new(atomic.Bool), new(atomic.Bool)
		removes.Store(true)
		reporter := fault.New(fault.Config{})
		stopReporter := StartRun(reporter.Run)
		reporter.Bind(node.DB, layer.Status)
		db := MustSucceed(cesium.Open(
			ctx,
			"",
			cesium.WithFS(unlinkFaultFS{
				FS:      mem,
				prefix:  fmt.Sprintf("%d/", data),
				dirs:    dirs,
				removes: removes,
			}),
			cesium.WithPointerLog(),
			cesium.WithErrorHandler(reporter.Handle),
		))
		stopDB := StartRun(db.Run)
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: other, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
		)).To(Succeed())
		clean := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{other},
			Clock:    other,
			Start:    telem.SecondTS,
		}))
		write := func(s telem.TimeStamp) {
			GinkgoHelper()
			MustSucceed2(clean.Write(
				ctx, telem.UnaryFrame(other, telem.NewSeriesSecondsTSV(s)), nil,
			))
			MustSucceed2(clean.Commit(ctx, nil))
			Expect(clean.Sync()).To(Succeed())
		}
		write(1)
		keys := []cesium.ChannelKey{idx, data}
		faulted := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    idx,
			Start:    telem.SecondTS,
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
		Expect(faulted.Sync()).To(MatchError(errUnlinkSync))
		dirs.Store(false)
		write(2)
		Eventually(faults).ShouldNot(BeEmpty())
		raised := faults()
		Expect(faulted.Close()).To(MatchError(errUnlinkSync))
		Expect(clean.Close()).To(Succeed())
		stopDB()
		Expect(db.Close()).To(Succeed())
		stopReporter()
		Expect(segs(mem)).To(Equal(1))

		// The next start, with a working disk.
		reporter = fault.New(fault.Config{})
		DeferCleanup(StartRun(reporter.Run))
		db = MustSucceed(cesium.Open(
			ctx,
			"",
			cesium.WithFS(mem),
			cesium.WithPointerLog(),
			cesium.WithErrorHandler(reporter.Handle),
		))
		DeferCleanup(func() { Expect(db.Close()).To(Succeed()) })
		DeferCleanup(StartRun(db.Run))
		Eventually(segs).WithArguments(mem).Should(BeZero())
		reporter.Bind(node.DB, layer.Status)
		for _, key := range raised {
			Eventually(func() error {
				var st status.Status[any]
				return layer.Status.NewRetrieve[any]().
					Where(status.MatchKeys[any](key)).
					Entry(&st).
					Exec(ctx, node.DB)
			}).Should(MatchError(query.ErrNotFound), "status %s", key)
		}
	})
})
