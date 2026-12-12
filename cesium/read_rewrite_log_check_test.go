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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a read on the pointer log that a delete and a rewrite race",
	func() {
		for fsName, makeFS := range FileSystems {
			Context("FS: "+fsName, func() {
				DescribeTable(
					"Should give each channel its old samples up to an instant and then "+
						"only new samples after it, each at the stamp of its own version",
					func(ctx SpecContext, timed bool) {
						h := &readHold{
							entered: make(chan struct{}),
							release: make(chan struct{}),
						}
						db := mustOpenDBOnFS(
							ctx,
							&holdReadFS{FS: makeFS(), h: h},
							cesium.WithPointerLog(),
						)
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
							MustSucceed2(
								w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
									telem.NewSeries(stamps),
									telem.NewSeries(values(n, base)),
									telem.NewSeries(values(n, 2*base)),
								}), nil),
							)
							MustSucceed2(w.Commit(ctx, nil))
							Expect(w.Close()).To(Succeed())
						}
						write(telem.Second, 10, 0)
						cfg := cesium.IteratorConfig{
							Bounds:   telem.TimeRangeMax,
							Channels: []cesium.ChannelKey{a, b},
						}
						if timed {
							cfg.Timed = cfg.Channels
						}
						iter := MustSucceed(db.OpenIterator(cfg))
						Expect(iter.SeekFirst()).To(BeTrue())
						next, done := make(chan bool, 1), make(chan struct{})
						rewritten := make(chan struct{})
						DeferCleanup(func() {
							select {
							case <-h.release:
							default:
								close(h.release)
							}
							Eventually(done).Should(BeClosed())
							Eventually(rewritten).Should(BeClosed())
							Expect(iter.Close()).To(Succeed())
						})
						h.mu.Lock()
						h.prefix, h.armed = "", true
						h.mu.Unlock()
						go func() {
							defer close(done)
							next <- iter.Next(telem.TimeSpanMax)
						}()
						By("Holding the read inside its first file read")
						Eventually(h.entered).Should(BeClosed())
						var deleteErr error
						go func() {
							defer GinkgoRecover()
							defer close(rewritten)
							deleteErr = db.DeleteTimeRange(
								ctx,
								keys,
								(10 * telem.SecondTS).Range(20*telem.SecondTS),
							)
							if deleteErr == nil {
								write(500*telem.Millisecond, 21, 1000)
							}
						}()
						// The delete either runs under the held read or waits for it.
						select {
						case <-rewritten:
						case <-time.After(2 * time.Second):
						}
						close(h.release)
						Eventually(next).Should(Receive(BeTrue()))
						Eventually(rewritten).Should(BeClosed())
						Expect(deleteErr).ToNot(HaveOccurred())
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
						if timed {
							stampsOf := func(s telem.Series) []telem.TimeStamp {
								GinkgoHelper()
								sb := s.AlignmentBounds()
								for _, c := range fr.Get(idx).Series {
									cb := c.AlignmentBounds()
									if cb.Lower.DomainIndex() != sb.Lower.DomainIndex() ||
										sb.Lower < cb.Lower ||
										sb.Upper > cb.Upper {
										continue
									}
									from := int(sb.Lower - cb.Lower)
									return c.Unmarshal[telem.TimeStamp]()[from : from+int(s.Len())]
								}
								Fail("no series of the clock covers a series")
								return nil
							}
							instants := func(s telem.Series, base int64) []telem.TimeStamp {
								v := s.Unmarshal[int64]()
								out := make([]telem.TimeStamp, len(v))
								for i, x := range v {
									out[i] = telem.TimeStamp(10+x) * telem.SecondTS
									if x >= base {
										out[i] = 10*telem.SecondTS + telem.TimeStamp(
											x-base,
										)*
											telem.TimeStamp(
												500*telem.Millisecond,
											)
									}
								}
								return out
							}
							By(
								"Stamping each sample with the instant of its own version",
							)
							for key, base := range map[cesium.ChannelKey]int64{
								a: 1000,
								b: 2000,
							} {
								for _, s := range fr.Get(key).Series {
									Expect(stampsOf(s)).To(Equal(instants(s, base)))
								}
							}
						}
						By("Storing the rewrite")
						stored := MustSucceed(db.Read(ctx, telem.TimeRangeMax, a, b))
						Expect(stored.Get(a).Series).To(HaveLen(1))
						Expect(stored.Get(a).Series[0].Unmarshal[int64]()).
							To(Equal(values(21, 1000)))
						Expect(stored.Get(b).Series).To(HaveLen(1))
						Expect(stored.Get(b).Series[0].Unmarshal[int64]()).
							To(Equal(values(21, 2000)))
					},
					Entry("a read with no clock", false),
					Entry("a read that holds the stamps of each channel", true),
				)
			})
		}
	})
