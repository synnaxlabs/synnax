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
	xerrors "github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// commitGateFS holds the first write of a file under prefix, once armed, until release
// closes. It records the path of each write while armed.
type commitGateFS struct {
	xfs.FS
	dir string
	g   *commitGate
}

type commitGate struct {
	mu               sync.Mutex
	prefix           string
	armed            bool
	writes           []string
	entered, release chan struct{}
}

func (f *commitGateFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	return &commitGateFile{File: file, name: path.Join(f.dir, name), g: f.g}, nil
}

func (f *commitGateFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return &commitGateFS{FS: sub, dir: path.Join(f.dir, name), g: f.g}, nil
}

type commitGateFile struct {
	xfs.File
	name string
	g    *commitGate
}

func (f *commitGateFile) wait() {
	g := f.g
	g.mu.Lock()
	hold := false
	if g.armed {
		g.writes = append(g.writes, f.name)
		if strings.HasPrefix(f.name, g.prefix) {
			hold, g.armed = true, false
		}
	}
	g.mu.Unlock()
	if hold {
		close(g.entered)
		<-g.release
	}
}

func (f *commitGateFile) Write(p []byte) (int, error) {
	f.wait()
	return f.File.Write(p)
}

func (f *commitGateFile) WriteAt(p []byte, off int64) (int, error) {
	f.wait()
	return f.File.WriteAt(p, off)
}

var _ = Describe("Check: a commit that reveals the staged domain of another writer",
	func() {
		for fsName, makeFS := range FileSystems {
			Context("FS: "+fsName, func() {
				It(
					"Should call a history handler after the commit releases its locks, "+
						"so that the handler can commit another writer of the channel",
					func(ctx SpecContext) {
						// attempt returns false when the commits of the first writer
						// run in an order that does not open the window, so the spec
						// tries again.
						attempt := func() bool {
							GinkgoHelper()
							g := &commitGate{
								entered: make(chan struct{}),
								release: make(chan struct{}),
							}
							db := mustOpenDBOnFS(
								ctx,
								&commitGateFS{FS: makeFS(), g: g},
								cesium.WithFileSizeCap(8*telem.Byte),
							)
							index, data, data2 := GenerateChannelKey(), GenerateChannelKey(),
								GenerateChannelKey()
							Expect(db.CreateChannel(
								ctx,
								cesium.Channel{
									Key:      index,
									IsIndex:  true,
									DataType: telem.TimestampT,
								},
								cesium.Channel{
									Key:      data,
									Index:    index,
									DataType: telem.Int64T,
								},
								cesium.Channel{
									Key:      data2,
									Index:    index,
									DataType: telem.Int64T,
								},
							)).To(Succeed())
							By("Stamping 10 to 19 s, and storing later samples at 30 s")
							stamps := make([]telem.TimeStamp, 10)
							for i := range stamps {
								stamps[i] = telem.TimeStamp(10+i) * telem.SecondTS
							}
							cw := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Channels: []cesium.ChannelKey{index},
								Clock:    index,
								Start:    10 * telem.SecondTS,
							}))
							MustSucceed2(cw.Write(ctx, telem.UnaryFrame(
								index,
								telem.NewSeriesV(stamps...),
							), nil))
							MustSucceed2(cw.Commit(ctx, nil))
							Expect(cw.Close(ctx)).To(Succeed())
							all := []cesium.ChannelKey{index, data, data2}
							lw := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Channels: all,
								Clock:    index,
								Start:    30 * telem.SecondTS,
							}))
							MustSucceed2(
								lw.Write(ctx, telem.MultiFrame(all, []telem.Series{
									telem.NewSeriesSecondsTSV(30, 31),
									telem.NewSeriesV[int64](8, 9),
									telem.NewSeriesV[int64](80, 90),
								}), nil),
							)
							MustSucceed2(lw.Commit(ctx, nil))
							Expect(lw.Close(ctx)).To(Succeed())
							pair := []cesium.ChannelKey{data, data2}
							a := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Channels: pair,
								Clock:    index,
								Start:    10 * telem.SecondTS,
							}))
							b := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Channels: []cesium.ChannelKey{data},
								Clock:    index,
								Start:    12 * telem.SecondTS,
							}))
							MustSucceed2(
								a.Write(ctx, telem.MultiFrame(pair, []telem.Series{
									telem.NewSeriesV[int64](1, 2),
									telem.NewSeriesV[int64](10, 20),
								}), nil),
							)
							dataDir := strconv.Itoa(int(data)) + "/"
							g.mu.Lock()
							g.prefix, g.armed = strconv.Itoa(int(data2))+"/", true
							g.mu.Unlock()
							var once sync.Once
							open := func() {
								once.Do(func() {
									g.mu.Lock()
									g.armed = false
									g.mu.Unlock()
									close(g.release)
								})
							}
							DeferCleanup(open)
							aDone := make(chan error, 1)
							go func() {
								_, _, err := a.Commit(ctx, nil)
								aDone <- err
							}()
							By(
								"Holding the first writer in the commit of its second channel",
							)
							Eventually(g.entered).Should(BeClosed())
							g.mu.Lock()
							first := false
							for _, w := range g.writes {
								first = first || strings.HasPrefix(w, dataDir)
							}
							g.mu.Unlock()
							if !first {
								open()
								Eventually(aDone).Should(Receive(Succeed()))
								Expect(a.Close(ctx)).To(Succeed())
								Expect(b.Close(ctx)).To(Succeed())
								return false
							}
							var (
								fired, fast atomic.Bool
								otherErr    error
								finished    = make(chan struct{})
							)
							disconnect := db.OnHistoryChange(
								func(context.Context, cesium.HistoryChange) {
									if !fired.CompareAndSwap(false, true) {
										return
									}
									go func() {
										defer GinkgoRecover()
										defer close(finished)
										otherErr = func() error {
											o, err := db.OpenWriter(
												ctx,
												cesium.WriterConfig{
													Channels: []cesium.ChannelKey{data},
													Clock:    index,
													Start:    15 * telem.SecondTS,
												},
											)
											if err != nil {
												return err
											}
											if _, _, err = o.Write(
												ctx,
												telem.UnaryFrame(
													data,
													telem.NewSeriesV[int64](5),
												),
												nil,
											); err == nil {
												_, _, err = o.Commit(ctx, nil)
											}
											return xerrors.Join(err, o.Close(ctx))
										}()
									}()
									select {
									case <-finished:
										fast.Store(true)
									case <-time.After(2 * time.Second):
									}
								},
							)
							By(
								"Committing the second writer while the first holds its group",
							)
							MustSucceed2(b.Write(ctx, telem.UnaryFrame(
								data,
								telem.NewSeriesV[int64](3),
							), nil))
							bDone := make(chan error, 1)
							go func() {
								_, _, err := b.Commit(ctx, nil)
								bDone <- err
							}()
							Eventually(bDone, 10*time.Second).Should(Receive(Succeed()))
							open()
							Eventually(aDone).Should(Receive(Succeed()))
							Expect(a.Close(ctx)).To(Succeed())
							Expect(b.Close(ctx)).To(Succeed())
							disconnect()
							Expect(fired.Load()).To(BeTrue())
							Eventually(finished).Should(BeClosed())
							Expect(otherErr).ToNot(HaveOccurred())
							Expect(fast.Load()).To(
								BeTrue(),
								"the commit in the history handler waited for the commit "+
									"of the second writer",
							)
							return true
						}
						for range 16 {
							if attempt() {
								return
							}
						}
						Fail("the first writer never committed its first channel first")
					},
				)
			})
		}
	})
