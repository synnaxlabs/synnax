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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// holdReadFS holds the first ReadAt of a file under prefix, once armed, until release
// closes.
type holdReadFS struct {
	xfs.FS
	dir string
	h   *readHold
}

type readHold struct {
	mu               sync.Mutex
	prefix           string
	armed            bool
	entered, release chan struct{}
}

func (f *holdReadFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	return &holdReadFile{File: file, name: path.Join(f.dir, name), h: f.h}, nil
}

func (f *holdReadFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return &holdReadFS{FS: sub, dir: path.Join(f.dir, name), h: f.h}, nil
}

type holdReadFile struct {
	xfs.File
	name string
	h    *readHold
}

func (f *holdReadFile) ReadAt(p []byte, off int64) (int, error) {
	h := f.h
	h.mu.Lock()
	hold := h.armed && strings.HasPrefix(f.name, h.prefix)
	if hold {
		h.armed = false
	}
	h.mu.Unlock()
	if hold {
		close(h.entered)
		<-h.release
	}
	return f.File.ReadAt(p, off)
}

var _ = Describe("Check: a read that a delete and a rewrite race", func() {
	for fsName, makeFS := range FileSystems {
		Context("FS: "+fsName, func() {
			DescribeTable(
				"Should give each channel its old samples up to an instant and then only "+
					"new samples after it, and store the rewrite",
				func(
					ctx SpecContext,
					config func(channels []cesium.ChannelKey) cesium.IteratorConfig,
				) {
					h := &readHold{
						entered: make(chan struct{}),
						release: make(chan struct{}),
					}
					db := mustOpenDBOnFS(ctx, &holdReadFS{FS: makeFS(), h: h})
					idx, a, b := GenerateChannelKey(), GenerateChannelKey(),
						GenerateChannelKey()
					keys := []cesium.ChannelKey{idx, a, b}
					Expect(db.CreateChannel(
						ctx,
						cesium.Channel{
							Key:      idx,
							IsIndex:  true,
							DataType: telem.TimestampT,
						},
						cesium.Channel{Key: a, Index: idx, DataType: telem.Int64T},
						cesium.Channel{Key: b, Index: idx, DataType: telem.Int64T},
					)).To(Succeed())
					values := func(n int, base int64) []int64 {
						v := make([]int64, n)
						for i := range v {
							v[i] = base + int64(i)
						}
						return v
					}
					write := func(step telem.TimeSpan, n int, base int64) {
						GinkgoHelper()
						stamps := make([]telem.TimeStamp, n)
						for i := range stamps {
							stamps[i] = 10*telem.SecondTS + telem.TimeStamp(i)*
								telem.TimeStamp(step)
						}
						w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels: keys,
							Clock:    idx,
							Start:    stamps[0],
						}))
						MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
							telem.NewSeries(stamps),
							telem.NewSeries(values(n, base)),
							telem.NewSeries(values(n, 2*base)),
						}), nil))
						MustSucceed2(w.Commit(ctx, nil))
						Expect(w.Close()).To(Succeed())
					}
					write(telem.Second, 10, 0)
					iter := MustSucceed(
						db.OpenIterator(config([]cesium.ChannelKey{a, b})),
					)
					Expect(iter.SeekFirst()).To(BeTrue())
					next, done := make(chan bool, 1), make(chan struct{})
					DeferCleanup(func() {
						select {
						case <-h.release:
						default:
							close(h.release)
						}
						Eventually(done).Should(BeClosed())
						Expect(iter.Close()).To(Succeed())
					})
					h.mu.Lock()
					h.prefix, h.armed = strconv.FormatUint(uint64(a), 10)+"/", true
					h.mu.Unlock()
					go func() {
						defer close(done)
						next <- iter.Next(telem.TimeSpanMax)
					}()
					By(
						"Holding the read inside the first file read of the first channel",
					)
					Eventually(h.entered).Should(BeClosed())
					Expect(db.DeleteTimeRange(
						ctx,
						keys,
						(10 * telem.SecondTS).Range(20*telem.SecondTS),
					)).To(Succeed())
					write(500*telem.Millisecond, 21, 1000)
					close(h.release)
					By("Giving each channel the samples of one version")
					Eventually(next).Should(Receive(BeTrue()))
					fr := iter.Value()
					Expect(iter.Error()).To(Succeed())
					version := func(key cesium.ChannelKey) []int64 {
						GinkgoHelper()
						v := make([]int64, 0, 21)
						for _, s := range fr.Get(key).Series {
							v = append(v, s.Unmarshal[int64]()...)
						}
						return v
					}
					// The old sample v is at 10+v s, and the new sample base+j is at
					// 10+j/2 s, so the values give each sample's instant.
					oneVersion := func(v []int64, base int64) {
						GinkgoHelper()
						old := 0
						for old < min(len(v), 10) && v[old] == int64(old) {
							old++
						}
						Expect(old).To(
							BeNumerically(">", 0),
							"the read starts with the old sample at 10 s",
						)
						tail := v[old:]
						if len(tail) == 0 {
							return
						}
						first := tail[0] - base
						Expect(first).To(
							BeNumerically(">=", 2*old-1),
							"each new sample is after the last old instant",
						)
						Expect(tail).To(Equal(values(len(tail), tail[0])))
						Expect(first + int64(len(tail))).To(BeNumerically("<=", 21))
					}
					oneVersion(version(a), 1000)
					oneVersion(version(b), 2000)
					Expect(iter.Close()).To(Succeed())
					By("Storing the rewrite")
					stored := MustSucceed(db.Read(ctx, telem.TimeRangeMax, a, b))
					Expect(stored.Get(a).Series).To(HaveLen(1))
					Expect(stored.Get(a).Series[0].Unmarshal[int64]()).
						To(Equal(values(21, 1000)))
					Expect(stored.Get(b).Series).To(HaveLen(1))
					Expect(stored.Get(b).Series[0].Unmarshal[int64]()).
						To(Equal(values(21, 2000)))
				},
				Entry("a read with no clock", func(
					channels []cesium.ChannelKey,
				) cesium.IteratorConfig {
					return cesium.IteratorConfig{
						Bounds:   telem.TimeRangeMax,
						Channels: channels,
					}
				}),
			)
		})
	}
})
