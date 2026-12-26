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
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// removeGateFS refuses each Remove under the directory in refuse, and holds each Remove
// under the directory in hold until it receives from release or release closes.
type removeGateFS struct {
	xfs.FS
	dir           string
	refuse, hold  *atomic.Pointer[string]
	held, release chan struct{}
}

func underDir(name string, dir *string) bool {
	return dir != nil && (name == *dir || strings.HasPrefix(name, *dir+"/"))
}

func (f *removeGateFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	c := *f
	c.FS, c.dir = sub, path.Join(f.dir, name)
	return &c, nil
}

func (f *removeGateFS) Remove(name string) error {
	full := path.Join(f.dir, name)
	if underDir(full, f.refuse.Load()) {
		return errRemoveRefused
	}
	if underDir(full, f.hold.Load()) {
		select {
		case f.held <- struct{}{}:
		default:
		}
		<-f.release
	}
	return f.FS.Remove(name)
}

var _ = Describe("WaitRemoved check of a key in removal", func() {
	var (
		fs      *removeGateFS
		db      *cesium.DB
		errs    chan error
		release func()
	)
	BeforeEach(func(ctx SpecContext) {
		fs = &removeGateFS{
			FS:      xfs.NewMem(),
			refuse:  &atomic.Pointer[string]{},
			hold:    &atomic.Pointer[string]{},
			held:    make(chan struct{}, 1),
			release: make(chan struct{}),
		}
		errs = make(chan error, 10)
		db = DeferCloseContext(openDBOnFS(
			ctx,
			fs,
			cesium.WithErrorHandler(func(err error) { errs <- err }),
		))
		StartRun(db.Run)
		release = sync.OnceFunc(func() { close(fs.release) })
		DeferCleanup(func() { release() })
	})
	// writeIndexes commits one sample to each of keys, each an index of its own.
	writeIndexes := func(ctx SpecContext, keys ...cesium.ChannelKey) {
		GinkgoHelper()
		for _, key := range keys {
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{key},
				Clock:    key,
				Start:    telem.SecondTS,
				Types: testutil.Types(testutil.Channel{
					Key: key, IsIndex: true, DataType: telem.TimestampT,
				}),
			}))
			MustSucceed2(w.Write(
				ctx, telem.UnaryFrame(key, telem.NewSeriesSecondsTSV(1)), nil,
			))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
		}
	}
	wait := func(ctx SpecContext, key cesium.ChannelKey) chan error {
		waited := make(chan error, 1)
		go func() { waited <- db.WaitRemoved(ctx, []cesium.ChannelKey{key}) }()
		return waited
	}
	// expectGone waits until dir is gone. The wait for a key can end while an unlink of
	// one of its segments is in flight, and the directory then goes after that unlink.
	expectGone := func(dir string) {
		GinkgoHelper()
		Eventually(func() (bool, error) { return fs.Exists(dir) }).Should(BeFalse())
	}

	It("Should not end the wait on the failed removal of another key", func(
		ctx SpecContext,
	) {
		failing, other := GenerateChannelKey(), GenerateChannelKey()
		writeIndexes(ctx, failing, other)
		failingDir, otherDir := strconv.Itoa(int(failing)), strconv.Itoa(int(other))
		fs.refuse.Store(&failingDir)
		Expect(db.Delete([]cesium.ChannelKey{failing})).To(Succeed())
		Eventually(errs).Should(Receive(MatchError(errRemoveRefused)))
		fs.hold.Store(&otherDir)
		Expect(db.Delete([]cesium.ChannelKey{other})).To(Succeed())
		Eventually(fs.held).Should(Receive())
		waited := wait(ctx, other)
		Consistently(waited, 100*time.Millisecond).ShouldNot(Receive())
		release()
		Eventually(waited).Should(Receive(BeNil()))
		expectGone(otherDir)
	})

	It("Should end the wait for a removed key while the removal of a later key of the "+
		"same delete is held", func(ctx SpecContext) {
		first, later := GenerateChannelKey(), GenerateChannelKey()
		Expect(first).To(BeNumerically("<", later))
		writeIndexes(ctx, first, later)
		firstDir, laterDir := strconv.Itoa(int(first)), strconv.Itoa(int(later))
		fs.hold.Store(&firstDir)
		Expect(db.Delete([]cesium.ChannelKey{first, later})).To(Succeed())
		Eventually(fs.held).Should(Receive())
		waited := wait(ctx, first)
		Consistently(waited, 50*time.Millisecond).ShouldNot(Receive())
		fs.hold.Store(&laterDir)
		fs.release <- struct{}{}
		Eventually(fs.held).Should(Receive())
		Eventually(waited).Should(Receive(BeNil()))
		expectGone(firstDir)
		release()
		Eventually(wait(ctx, later)).Should(Receive(BeNil()))
		expectGone(laterDir)
	})
})
