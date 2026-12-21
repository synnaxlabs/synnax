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
	"math/rand/v2"
	"path"
	"strconv"
	"strings"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// tryFS holds the first Remove of a segment file in the directory held, which is the
// end of an encode try that did not fit. It closes tried, then waits for resume. dir is
// the path of the FS from the root.
type tryFS struct {
	xfs.FS
	dir, held     string
	once          *sync.Once
	tried, resume chan struct{}
}

func (f tryFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	f.FS, f.dir = sub, path.Join(f.dir, name)
	return f, nil
}

func (f tryFS) Remove(name string) error {
	if strings.HasSuffix(name, ".seg") && path.Dir(path.Join(f.dir, name)) == f.held {
		f.once.Do(func() {
			close(f.tried)
			<-f.resume
		})
	}
	return f.FS.Remove(name)
}

var _ = Describe("A delete during an encode try", func() {
	It("Should encode a clock whose irregular stamps it removed", func(
		ctx SpecContext,
	) {
		const irregular, regular = 30_000, 20_000
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		keys := []cesium.ChannelKey{idx, data}
		dir := strconv.FormatUint(uint64(idx), 10)
		mem := xfs.NewMem()
		fs := tryFS{
			FS:     mem,
			held:   dir,
			once:   &sync.Once{},
			tried:  make(chan struct{}),
			resume: make(chan struct{}),
		}
		resume := sync.OnceFunc(func() { close(fs.resume) })
		db := MustOpenContext(cesium.Open(
			ctx,
			"",
			cesium.WithFS(fs),
			cesium.WithPointerLog(),
			cesium.WithGCConfig(cesium.GCConfig{Rate: 1 << 30}),
		))
		StartRun(db.Run)
		DeferCleanup(resume)
		types := testutil.Types(
			testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			testutil.Channel{Key: data, Index: idx, DataType: telem.Int64T},
		)
		write := func(stamps []telem.TimeStamp) {
			GinkgoHelper()
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    idx,
				Start:    stamps[0],
				Types:    types,
			}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeries(stamps),
				telem.NewSeries(make([]int64, len(stamps))),
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
		}
		r := rand.New(rand.NewPCG(3, 4))
		stamps := make([]telem.TimeStamp, irregular+regular)
		x := telem.SecondTS
		for i := range stamps {
			if i < irregular {
				x += telem.TimeStamp(1 + r.Int64N(1_000_000))
			} else {
				x += 40_000
			}
			stamps[i] = x
		}
		write(stamps)
		// A sample past the span bound seals the segments of stamps.
		write([]telem.TimeStamp{x + (1<<22)*telem.SecondTS})
		Eventually(fs.tried).Should(BeClosed())
		dead := stamps[0].Range(stamps[irregular])
		Expect(db.DeleteTimeRange(ctx, keys, nil, dead)).To(Succeed())
		resume()
		// Version 2 gives these stamps one block and its trailer, and version 1 three.
		Eventually(func() []int64 {
			var sizes []int64
			for _, e := range MustSucceed(mem.List(dir)) {
				if strings.HasSuffix(e.Name(), ".seg") {
					sizes = append(sizes, e.Size())
				}
			}
			return sizes
		}).Should(ConsistOf(int64(65_540), int64(8)))
	})
})
