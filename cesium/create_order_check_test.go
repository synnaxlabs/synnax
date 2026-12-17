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
	"encoding/json"
	"path"
	"strconv"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// indexLastFS holds the rename that makes the meta file of the channel in the
// directory index whole, until a rename in the directory of another channel, or for
// 200 ms when no other channel can rename first.
type indexLastFS struct {
	xfs.FS
	renamed chan struct{}
	signal  func()
	dir     string
	index   string
}

func (f indexLastFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	f.FS = sub
	f.dir = path.Join(f.dir, name)
	return f, nil
}

func (f indexLastFS) Rename(from, to string) error {
	if f.dir == f.index {
		select {
		case <-f.renamed:
		case <-time.After(200 * time.Millisecond):
		}
		return f.FS.Rename(from, to)
	}
	err := f.FS.Rename(from, to)
	if f.dir != "" {
		f.signal()
	}
	return err
}

var _ = Describe("Create order", func() {
	const index cesium.ChannelKey = 1
	data := []cesium.ChannelKey{2, 3}
	// metaIn reports whether fs holds the whole meta file of the channel in dir.
	metaIn := func(fs xfs.FS, dir string) bool {
		b, err := xfs.ReadFile(fs, path.Join(dir, "meta.json"))
		return err == nil && len(b) > 0 && json.Valid(b)
	}

	It("Should never keep the meta file of a data channel without the meta file of "+
		"its index, and should open and report each channel it skips, after a crash "+
		"at any step of a create of both",
		func(ctx SpecContext) {
			disk := MustSucceed(fault.New(fault.Config{}))
			m := &createImager{disk: disk}
			renamed := make(chan struct{})
			db := openDBOnFS(ctx, indexLastFS{
				FS:      createImageFS{FS: disk, m: m},
				renamed: renamed,
				signal:  sync.OnceFunc(func() { close(renamed) }),
				index:   channelKeyToPath(index),
			})
			stop := GoRun(ctx, db.Run)
			m.armed.Store(true)
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{Key: index, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: data[0], Index: index, DataType: telem.Int64T},
				cesium.Channel{Key: data[1], Index: index, DataType: telem.Float64T},
			)).To(Succeed())
			m.armed.Store(false)
			Expect(stop()).To(Succeed())
			Expect(db.Close(ctx)).To(Succeed())
			Expect(m.err).ToNot(HaveOccurred())
			Expect(m.images).ToNot(BeEmpty())
			for _, img := range m.images {
				for _, key := range data {
					if !metaIn(img.disk, channelKeyToPath(key)) {
						continue
					}
					Expect(metaIn(img.disk, channelKeyToPath(index))).To(
						BeTrue(),
						"channel %d holds a whole meta file on index %d, which holds "+
							"none, after a crash at the %s",
						key,
						index,
						img.step,
					)
				}
				// Open skips and reports each channel directory that a crash left with
				// no whole meta file, and opens the others.
				var (
					kept     []cesium.ChannelKey
					skipped  []any
					reported []error
				)
				for _, info := range MustSucceed(img.disk.List("")) {
					key, err := strconv.Atoi(info.Name())
					if err != nil || !info.IsDir() {
						continue
					}
					if metaIn(img.disk, info.Name()) {
						kept = append(kept, cesium.ChannelKey(key))
						continue
					}
					skipped = append(skipped, SatisfyAll(
						MatchError(cesium.ErrMetaInvalid),
						MatchError(ContainSubstring("channel <%d>", key)),
					))
				}
				recovered, err := cesium.Open(
					ctx,
					"",
					cesium.WithFS(img.disk),
					cesium.WithInstrumentation(PanicLogger()),
					cesium.WithErrorHandler(func(err error) {
						reported = append(reported, err)
					}),
				)
				Expect(err).ToNot(
					HaveOccurred(),
					"open after a crash at the %s",
					img.step,
				)
				for _, key := range kept {
					Expect(recovered.RetrieveChannel(ctx, key)).To(
						HaveField("Key", key),
						"channel %d after a crash at the %s",
						key,
						img.step,
					)
				}
				Expect(recovered.Close(ctx)).To(Succeed())
				Expect(reported).To(
					ConsistOf(skipped...),
					"the channels that the open after a crash at the %s skipped",
					img.step,
				)
			}
		})
})
