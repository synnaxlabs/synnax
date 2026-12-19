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
	"math/rand/v2"
	"os"
	"path"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a root that lost log 1 or each head", func() {
	const clock cesium.ChannelKey = 1
	var fs xfs.FS
	BeforeEach(func() {
		DeferCleanup(func() { fs = nil })
	})
	BeforeEach(func() {
		fs = xfs.NewMem()
		DeferCleanup(func() { fs = nil })
	})
	open := func(ctx context.Context) (*cesium.DB, error) {
		return cesium.Open(
			ctx,
			"",
			cesium.WithFS(fs),
			cesium.WithPointerLog(),
			cesium.WithRandom(rand.NewPCG(1, 2)),
			cesium.WithLogFileSize(minLogFileSize),
		)
	}
	// fill commits one synced sample in each second from 1 until the root holds the
	// file of log g, and one more.
	fill := func(ctx context.Context, g uint64) {
		GinkgoHelper()
		db := MustSucceed(open(ctx))
		stop := GoRun(ctx, db.Run)
		w, commit := openClock(ctx, db, clock)
		second := telem.TimeStamp(1)
		for ; !MustSucceed(fs.Exists(log.Name(g))); second++ {
			Expect(commit(second)).To(Succeed())
		}
		Expect(commit(second)).To(Succeed())
		Expect(errors.Join(w.Close(ctx), stop(), db.Close(ctx))).To(Succeed())
	}
	// files returns the bytes of each file of the root, by path.
	files := func() map[string][]byte {
		GinkgoHelper()
		out := make(map[string][]byte)
		var walk func(dir string)
		walk = func(dir string) {
			for _, info := range MustSucceed(fs.List(dir)) {
				name := path.Join(dir, info.Name())
				if info.IsDir() {
					walk(name)
					continue
				}
				out[name] = MustSucceed(xfs.ReadFile(fs, name))
			}
		}
		walk("")
		return out
	}
	write := func(name string, off int64, b []byte) {
		GinkgoHelper()
		f := MustSucceed(fs.Open(name, os.O_RDWR))
		MustSucceed(f.WriteAt(b, off))
		Expect(f.Close()).To(Succeed())
	}
	remove := func(name string) {
		GinkgoHelper()
		Expect(fs.Remove(name)).To(Succeed())
	}

	refuse := func(ctx SpecContext, next uint64, lose func()) {
		fill(ctx, next)
		lose()
		before := files()
		for range 2 {
			Expect(open(ctx)).Error().To(MatchError(place.ErrCorrupt))
			Expect(files()).To(Equal(before))
		}
	}

	// Open syncs the header of log 1 before it asks for log 2, so no crash leaves log 2
	// in a root whose log 1 has no header.
	DescribeTable("Should refuse a root that lost log 1, and change no file", refuse,
		Entry("when log 1 holds only zeros and log 2 is there", uint64(2), func() {
			write(log.Name(1), 0, make([]byte, minLogFileSize))
		}),
		Entry("when head 2 is damaged and log 1 holds only zeros", uint64(3), func() {
			write(checkpoint.Name(2), 40, []byte{0xFF})
			write(log.Name(1), 0, make([]byte, minLogFileSize))
		}),
	)

	// A create writes head 1 before the header of log 1, so a create that a crash cut
	// short leaves no header in a log.
	DescribeTable("Should refuse a root that lost each head, and change no file",
		refuse,
		Entry("when log 1 holds the samples", uint64(2), func() {
			remove(checkpoint.Name(1))
		}),
		Entry("when logs 1 and 2 hold the samples", uint64(3), func() {
			remove(checkpoint.Name(1))
			remove(checkpoint.Name(2))
		}),
	)
})
