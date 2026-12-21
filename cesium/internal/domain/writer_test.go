// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package domain_test

import (
	"context"
	"encoding/binary"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"github.com/synnaxlabs/x/validate"
)

func extractPointer(f xfs.File) (p struct {
	telem.TimeRange
	fileKey uint16
	offset  uint32
	length  uint32
},
) {
	GinkgoHelper()
	b := make([]byte, 26)
	MustSucceed(f.Read(b))
	p.Start = telem.TimeStamp(binary.LittleEndian.Uint64(b[:8]))
	p.End = telem.TimeStamp(binary.LittleEndian.Uint64(b[8:16]))
	p.fileKey = binary.LittleEndian.Uint16(b[16:18])
	p.offset = binary.LittleEndian.Uint32(b[18:22])
	p.length = binary.LittleEndian.Uint32(b[22:26])

	return p
}

// shiftedFS reports the first data file as shift bytes larger than it is.
type shiftedFS struct {
	xfs.FS
	shift int64
}

func (f shiftedFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	if name != "1.domain" {
		return file, nil
	}
	return shiftedFile{File: file, shift: f.shift}, nil
}

type shiftedFile struct {
	xfs.File
	shift int64
}

func (f shiftedFile) Stat() (xfs.FileInfo, error) {
	info, err := f.File.Stat()
	if err != nil {
		return nil, err
	}
	return shiftedInfo{FileInfo: info, shift: f.shift}, nil
}

type shiftedInfo struct {
	xfs.FileInfo
	shift int64
}

func (i shiftedInfo) Size() int64 { return i.FileInfo.Size() + i.shift }

func fileSizes(info []os.FileInfo) (sizes []telem.Size) {
	return lo.Map(
		info,
		func(info os.FileInfo, _ int) (sz telem.Size) { return telem.Size(info.Size()) },
	)
}

func filterDataFiles(info []os.FileInfo) []os.FileInfo {
	return lo.Filter(info, func(item os.FileInfo, _ int) bool {
		return item.Name() != "counter.domain" && item.Name() != "index.domain" &&
			item.Name() != "tombstone.domain"
	})
}

var _ = Describe("Writer Behavior", Ordered, func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, func() {
			var (
				db *domain.DB
				fs xfs.FS
			)
			BeforeEach(func() {
				fs = openFS()
				db = MustOpen(domain.Open(domain.Config{
					FS:              fs,
					Instrumentation: PanicLogger(),
				}))
			})
			Describe("Happiest of paths", func() {
				It("Should work with a preset end", func(ctx SpecContext) {
					w := MustSucceed(
						db.OpenWriter(
							ctx,
							domain.WriterConfig{
								Start: 10 * telem.SecondTS,
								End:   100 * telem.SecondTS,
							},
						),
					)
					Expect(w.Write([]byte{10, 11, 12, 13, 14})).To(Equal(5))
					Expect(w.Len()).To(Equal(int64(5)))
					Expect(
						w.CommitPrefix(ctx, 14*telem.SecondTS+1, w.Len(), nil),
					).To(Succeed())
					Expect(w.Write([]byte{15, 16, 17, 18, 19})).To(Equal(5))
					Expect(w.Len()).To(Equal(int64(10)))
					Expect(
						w.CommitPrefix(ctx, 19*telem.SecondTS+1, w.Len(), nil),
					).To(Succeed())
					Expect(w.Write([]byte{100, 101, 102, 103, 104})).To(Equal(5))
					Expect(w.Len()).To(Equal(int64(15)))
					Expect(
						w.CommitPrefix(ctx, 104*telem.SecondTS+1, w.Len(), nil),
					).To(MatchError(ContainSubstring("cannot be greater than preset end timestamp")))
					Expect(w.Close()).To(Succeed())
				})
			})
			Describe("Closed database", func() {
				It(
					"Should not allow opening a writer on a closed database",
					func(ctx SpecContext) {
						Expect(db.Close()).To(Succeed())
						Expect(db.OpenWriter(
							ctx,
							domain.WriterConfig{Start: 10 * telem.SecondTS},
						)).Error().To(MatchError(domain.ErrDBClosed))
					},
				)
			})
			Describe("Start Validation", func() {
				Context("No domain overlap", func() {
					It("Should successfully open the writer", func(ctx SpecContext) {
						w := MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{
							Start: 10 * telem.SecondTS,
						}))
						Expect(w.Close()).To(Succeed())
					})
				})
				Context("TimeRange overlap", func() {
					It("Should fail to open the writer", func(ctx SpecContext) {
						w := MustSucceed(db.OpenWriter(
							ctx,
							domain.WriterConfig{
								Start: 10 * telem.SecondTS,
							},
						))
						Expect(w.Write([]byte{1, 2, 3, 4, 5, 6})).To(Equal(6))
						Expect(
							w.CommitPrefix(ctx, 15*telem.SecondTS, w.Len(), nil),
						).To(Succeed())
						Expect(w.Close()).To(Succeed())
						Expect(db.OpenWriter(ctx, domain.WriterConfig{
							Start: 10 * telem.SecondTS,
						})).Error().To(MatchError(domain.ErrWriteConflict))
					})
				})
			})
			Describe("SetStart", func() {
				firstDomain := func(ctx SpecContext) telem.TimeRange {
					GinkgoHelper()
					i := db.OpenIterator(domain.IterRange(telem.TimeRangeMax))
					Expect(i.SeekFirst(ctx)).To(BeTrue())
					tr := i.TimeRange()
					Expect(i.Close()).To(Succeed())
					return tr
				}
				It(
					"Should not write until a writer opened without a start has one",
					func(ctx SpecContext) {
						w := MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{}))
						Expect(w.Write([]byte{1, 2, 3})).Error().
							To(MatchError(domain.ErrNoStart))
						Expect(w.SetStart(10 * telem.SecondTS)).To(Succeed())
						MustSucceed(w.Write([]byte{1, 2, 3}))
						Expect(
							w.CommitPrefix(ctx, 13*telem.SecondTS, w.Len(), nil),
						).To(Succeed())
						Expect(w.Close()).To(Succeed())
						Expect(firstDomain(ctx)).To(Equal(
							(10 * telem.SecondTS).Range(13 * telem.SecondTS),
						))
					},
				)
				It(
					"Should move the start before the first write",
					func(ctx SpecContext) {
						w := MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{
							Start: 10 * telem.SecondTS,
						}))
						Expect(w.SetStart(5 * telem.SecondTS)).To(Succeed())
						MustSucceed(w.Write([]byte{1, 2, 3}))
						Expect(
							w.CommitPrefix(ctx, 8*telem.SecondTS, w.Len(), nil),
						).To(Succeed())
						Expect(w.Close()).To(Succeed())
						Expect(firstDomain(ctx)).To(Equal(
							(5 * telem.SecondTS).Range(8 * telem.SecondTS),
						))
					},
				)
				It(
					"Should check stored data at the start instead of at open",
					func(ctx SpecContext) {
						writeDomain(
							ctx,
							db,
							(10 * telem.SecondTS).Range(20*telem.SecondTS),
							[]byte{1, 2, 3},
						)
						w := MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{}))
						Expect(w.SetStart(15 * telem.SecondTS)).To(And(
							MatchError(domain.ErrWriteConflict),
							MatchError(ContainSubstring(
								"cannot start writer because there is already data",
							)),
						))
						Expect(w.SetStart(20 * telem.SecondTS)).To(Succeed())
						Expect(w.Close()).To(Succeed())
					},
				)
				It("Should not set the start after a write", func(ctx SpecContext) {
					w := MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{
						Start: 10 * telem.SecondTS,
					}))
					MustSucceed(w.Write([]byte{1, 2, 3}))
					Expect(
						w.SetStart(5 * telem.SecondTS),
					).To(MatchError(domain.ErrStartAfterWrite))
					Expect(w.Close()).To(Succeed())
				})
				It("Should not set a start after a preset end", func(ctx SpecContext) {
					w := MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{
						End: 10 * telem.SecondTS,
					}))
					Expect(w.SetStart(15 * telem.SecondTS)).To(And(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring(
							"must not be after the preset end timestamp",
						)),
					))
					Expect(w.Close()).To(Succeed())
				})
			})
			Describe("Finish", func() {
				domains := func(ctx SpecContext) []telem.TimeRange {
					GinkgoHelper()
					i := db.OpenIterator(domain.IterRange(telem.TimeRangeMax))
					defer func() { Expect(i.Close()).To(Succeed()) }()
					var ranges []telem.TimeRange
					for ok := i.SeekFirst(ctx); ok; ok = i.Next() {
						ranges = append(ranges, i.TimeRange())
					}
					return ranges
				}
				openWithDomain := func(ctx SpecContext) *domain.Writer {
					GinkgoHelper()
					w := MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{
						Start: 10 * telem.SecondTS,
					}))
					MustSucceed(w.Write([]byte{1, 2, 3}))
					Expect(
						w.CommitPrefix(ctx, 13*telem.SecondTS, w.Len(), nil),
					).To(Succeed())
					return w
				}
				It(
					"Should store the next writes in a new domain",
					func(ctx SpecContext) {
						w := openWithDomain(ctx)
						Expect(w.Finish(ctx)).To(Succeed())
						Expect(w.Len()).To(BeZero())
						Expect(w.SetStart(20 * telem.SecondTS)).To(Succeed())
						MustSucceed(w.Write([]byte{4, 5}))
						Expect(
							w.CommitPrefix(ctx, 22*telem.SecondTS, w.Len(), nil),
						).To(Succeed())
						Expect(w.Close()).To(Succeed())
						Expect(domains(ctx)).To(Equal([]telem.TimeRange{
							(10 * telem.SecondTS).Range(13 * telem.SecondTS),
							(20 * telem.SecondTS).Range(22 * telem.SecondTS),
						}))
						i := db.OpenCursor(domain.IterRange(telem.TimeRangeMax))
						Expect(i.SeekLast(ctx)).To(BeTrue())
						r := MustSucceed(i.OpenReader(ctx))
						buf := make([]byte, 2)
						Expect(r.ReadAt(buf, 0)).To(Equal(2))
						Expect(buf).To(Equal([]byte{4, 5}))
						Expect(r.Close()).To(Succeed())
						Expect(i.Close()).To(Succeed())
					},
				)
				It(
					"Should not write until the next domain has a start",
					func(ctx SpecContext) {
						w := openWithDomain(ctx)
						Expect(w.Finish(ctx)).To(Succeed())
						Expect(
							w.Write([]byte{4}),
						).Error().
							To(MatchError(domain.ErrNoStart))
						Expect(w.Close()).To(Succeed())
					},
				)
				It("Should discard uncommitted data", func(ctx SpecContext) {
					w := openWithDomain(ctx)
					MustSucceed(w.Write([]byte{4, 5}))
					Expect(w.Finish(ctx)).To(Succeed())
					Expect(w.Close()).To(Succeed())
					i := db.OpenIterator(domain.IterRange(telem.TimeRangeMax))
					Expect(i.SeekFirst(ctx)).To(BeTrue())
					Expect(i.Size()).To(Equal(telem.Size(3)))
					Expect(i.Close()).To(Succeed())
				})
				It(
					"Should let another writer fill the time between two domains",
					func(ctx SpecContext) {
						w := openWithDomain(ctx)
						Expect(w.Finish(ctx)).To(Succeed())
						Expect(w.SetStart(20 * telem.SecondTS)).To(Succeed())
						MustSucceed(w.Write([]byte{4, 5}))
						Expect(
							w.CommitPrefix(ctx, 22*telem.SecondTS, w.Len(), nil),
						).To(Succeed())
						fill := MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{
							Start: 15 * telem.SecondTS,
						}))
						MustSucceed(fill.Write([]byte{6}))
						Expect(
							fill.CommitPrefix(ctx, 16*telem.SecondTS, fill.Len(), nil),
						).To(Succeed())
						Expect(fill.Close()).To(Succeed())
						Expect(w.Close()).To(Succeed())
						Expect(domains(ctx)).To(HaveLen(3))
					},
				)
				It(
					"Should fail to start a domain over the one it ended",
					func(ctx SpecContext) {
						w := openWithDomain(ctx)
						Expect(w.Finish(ctx)).To(Succeed())
						Expect(w.SetStart(12 * telem.SecondTS)).To(And(
							MatchError(domain.ErrWriteConflict),
							MatchError(ContainSubstring(
								"cannot start writer because there is already data",
							)),
						))
						Expect(w.Close()).To(Succeed())
					},
				)
				It("Should fail on a closed writer", func(ctx SpecContext) {
					w := openWithDomain(ctx)
					Expect(w.Close()).To(Succeed())
					Expect(w.Finish(ctx)).To(MatchError(domain.ErrWriterClosed))
				})
				It("Should keep both domains across a restart", func(ctx SpecContext) {
					w := MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{
						Start:                    10 * telem.SecondTS,
						AutoIndexPersistInterval: 1 * telem.Hour,
					}))
					MustSucceed(w.Write([]byte{1, 2, 3}))
					Expect(
						w.CommitPrefix(ctx, 13*telem.SecondTS, w.Len(), nil),
					).To(Succeed())
					Expect(w.Finish(ctx)).To(Succeed())
					Expect(w.SetStart(20 * telem.SecondTS)).To(Succeed())
					MustSucceed(w.Write([]byte{4, 5}))
					Expect(
						w.CommitPrefix(ctx, 22*telem.SecondTS, w.Len(), nil),
					).To(Succeed())
					Expect(w.Close()).To(Succeed())
					Expect(db.Close()).To(Succeed())
					db = MustOpen(domain.Open(domain.Config{
						FS:              fs,
						Instrumentation: PanicLogger(),
					}))
					Expect(domains(ctx)).To(HaveLen(2))
				})
			})
			Describe("CommitEnd", func() {
				It(
					"Should return the end of the last commit, or zero with no commit",
					func(ctx SpecContext) {
						w := MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{
							Start: 10 * telem.SecondTS,
						}))
						MustSucceed(w.Write([]byte{1, 2, 3}))
						Expect(w.CommitEnd()).To(BeZero())
						Expect(
							w.CommitPrefix(ctx, 13*telem.SecondTS, w.Len(), nil),
						).To(Succeed())
						Expect(w.CommitEnd()).To(Equal(13 * telem.SecondTS))
						MustSucceed(w.Write([]byte{4, 5}))
						Expect(
							w.CommitPrefix(ctx, 15*telem.SecondTS, w.Len(), nil),
						).To(Succeed())
						Expect(w.CommitEnd()).To(Equal(15 * telem.SecondTS))
						Expect(w.Finish(ctx)).To(Succeed())
						Expect(w.CommitEnd()).To(BeZero())
						Expect(w.Close()).To(Succeed())
					},
				)
			})
			Describe("CommitPrefix", func() {
				var w *domain.Writer
				BeforeEach(func(ctx SpecContext) {
					w = DeferClose(MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{
						Start: 10 * telem.SecondTS,
					})))
					MustSucceed(w.Write([]byte{1, 2, 3, 4, 5}))
				})
				// domains returns the time range and the bytes of each domain of db.
				domains := func(
					ctx SpecContext,
					db *domain.DB,
				) ([]telem.TimeRange, [][]byte) {
					GinkgoHelper()
					i := db.OpenCursor(domain.IterRange(telem.TimeRangeMax))
					defer func() { Expect(i.Close()).To(Succeed()) }()
					var (
						ranges []telem.TimeRange
						data   [][]byte
					)
					for ok := i.SeekFirst(ctx); ok; ok = i.Next() {
						r := MustSucceed(i.OpenReader(ctx))
						buf := make([]byte, i.Size())
						Expect(r.ReadAt(buf, 0)).To(Equal(len(buf)))
						Expect(r.Close()).To(Succeed())
						ranges = append(ranges, i.TimeRange())
						data = append(data, buf)
					}
					return ranges, data
				}
				committed := func(ctx SpecContext) (telem.TimeRange, []byte) {
					GinkgoHelper()
					i := db.OpenCursor(domain.IterRange(telem.TimeRangeMax))
					defer func() { Expect(i.Close()).To(Succeed()) }()
					Expect(i.SeekFirst(ctx)).To(BeTrue())
					tr := i.TimeRange()
					r := MustSucceed(i.OpenReader(ctx))
					defer func() { Expect(r.Close()).To(Succeed()) }()
					buf := make([]byte, i.Size())
					Expect(r.ReadAt(buf, 0)).To(Equal(len(buf)))
					Expect(i.Next()).To(BeFalse())
					return tr, buf
				}
				It("Should commit the first size bytes and leave the rest written",
					func(ctx SpecContext) {
						Expect(
							w.CommitPrefix(ctx, 13*telem.SecondTS, 3, nil),
						).To(Succeed())
						tr, buf := committed(ctx)
						Expect(
							tr,
						).To(Equal((10 * telem.SecondTS).Range(13 * telem.SecondTS)))
						Expect(buf).To(Equal([]byte{1, 2, 3}))
						Expect(w.Len()).To(Equal(int64(5)))
					},
				)
				It(
					"Should grow the same domain at a later commit",
					func(ctx SpecContext) {
						Expect(
							w.CommitPrefix(ctx, 13*telem.SecondTS, 3, nil),
						).To(Succeed())
						Expect(
							w.CommitPrefix(ctx, 15*telem.SecondTS, 5, nil),
						).To(Succeed())
						tr, buf := committed(ctx)
						Expect(
							tr,
						).To(Equal((10 * telem.SecondTS).Range(15 * telem.SecondTS)))
						Expect(buf).To(Equal([]byte{1, 2, 3, 4, 5}))
					},
				)
				DescribeTable("Should refuse a size outside the bytes it can commit",
					func(ctx SpecContext, before, size int64) {
						if before > 0 {
							Expect(
								w.CommitPrefix(ctx, 13*telem.SecondTS, before, nil),
							).To(Succeed())
						}
						end := w.CommitEnd()
						Expect(
							w.CommitPrefix(ctx, 15*telem.SecondTS, size, nil),
						).To(MatchError(validate.ErrValidation))
						Expect(w.CommitEnd()).To(Equal(end))
					},
					Entry("past the written bytes", int64(0), int64(6)),
					Entry("before the bytes of an earlier commit", int64(3), int64(2)),
				)
				It(
					"Should move the bytes past a commit that fills its file to the "+
						"next file",
					func(ctx SpecContext) {
						fs2 := openFS()
						db2 := MustOpen(domain.Open(domain.Config{
							FS:              fs2,
							FileSize:        10 * telem.Byte,
							Instrumentation: PanicLogger(),
						}))
						var sizes []int64
						w2 := DeferClose(MustSucceed(db2.OpenWriter(
							ctx,
							domain.WriterConfig{
								Start: 1 * telem.SecondTS,
								OnRollover: func(end telem.TimeStamp, size int64) {
									Expect(end).To(Equal(11 * telem.SecondTS))
									sizes = append(sizes, size)
								},
							},
						)))
						files := func() []int64 {
							GinkgoHelper()
							var sizes []int64
							for _, info := range MustSucceed(fs2.List("")) {
								stem, _ := strings.CutSuffix(info.Name(), ".domain")
								if _, err := strconv.Atoi(stem); err == nil {
									sizes = append(sizes, info.Size())
								}
							}
							return sizes
						}
						MustSucceed(w2.Write([]byte{
							1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14,
						}))
						Expect(
							w2.CommitPrefix(ctx, 11*telem.SecondTS, 11, nil),
						).To(Succeed())
						Expect(sizes).To(Equal([]int64{11}))
						Expect(files()).To(ConsistOf(int64(14), int64(3)))
						MustSucceed(w2.Write([]byte{15}))
						Expect(
							w2.CommitPrefix(ctx, 15*telem.SecondTS, 15, nil),
						).To(Succeed())
						Expect(files()).To(ConsistOf(int64(14), int64(4)))
						ranges, data := domains(ctx, db2)
						Expect(ranges).To(Equal([]telem.TimeRange{
							(1 * telem.SecondTS).Range(11 * telem.SecondTS),
							(11 * telem.SecondTS).Range(15 * telem.SecondTS),
						}))
						Expect(data).To(Equal([][]byte{
							{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11},
							{12, 13, 14, 15},
						}))
						Expect(sizes).To(Equal([]int64{11}))
					},
				)
				// faultDB opens a DB with a file size of 10 bytes on a file system that
				// fails what fs arms, and a writer on it with 14 bytes written.
				faultDB := func(
					ctx SpecContext,
					fs handleFaultFS,
				) (*domain.DB, *domain.Writer) {
					GinkgoHelper()
					fs.FS = openFS()
					db := MustOpen(domain.Open(domain.Config{
						FS:              fs,
						FileSize:        10 * telem.Byte,
						Instrumentation: PanicLogger(),
					}))
					w := MustSucceed(db.OpenWriter(
						ctx,
						domain.WriterConfig{Start: 1 * telem.SecondTS},
					))
					MustSucceed(w.Write([]byte{
						1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14,
					}))
					return db, w
				}
				It("Should keep the commit and close the writer when it cannot write "+
					"the bytes past the commit to the next file",
					func(ctx SpecContext) {
						failWrite := &atomic.Bool{}
						db2, w2 := faultDB(ctx, handleFaultFS{failWrite: failWrite})
						failWrite.Store(true)
						Expect(
							w2.CommitPrefix(ctx, 11*telem.SecondTS, 11, nil),
						).To(MatchError(errHandleFault))
						Expect(w2.Write([]byte{15})).Error().
							To(MatchError(domain.ErrWriterClosed))
						Expect(w2.Close()).To(Succeed())
						ranges, data := domains(ctx, db2)
						Expect(ranges).To(Equal([]telem.TimeRange{
							(1 * telem.SecondTS).Range(11 * telem.SecondTS),
						}))
						Expect(
							data,
						).To(Equal([][]byte{{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11}}))
					})
				It(
					"Should commit nothing and keep the writer open when it cannot "+
						"read back the bytes past the commit",
					func(ctx SpecContext) {
						failRead := &atomic.Bool{}
						db2, w2 := faultDB(ctx, handleFaultFS{failRead: failRead})
						DeferClose(w2)
						failRead.Store(true)
						Expect(
							w2.CommitPrefix(ctx, 11*telem.SecondTS, 11, nil),
						).To(MatchError(errHandleFault))
						Expect(domains(ctx, db2)).To(BeEmpty())
						Expect(
							w2.CommitPrefix(ctx, 11*telem.SecondTS, 11, nil),
						).To(Succeed())
						MustSucceed(w2.Write([]byte{15}))
						Expect(
							w2.CommitPrefix(ctx, 15*telem.SecondTS, 15, nil),
						).To(Succeed())
						ranges, data := domains(ctx, db2)
						Expect(ranges).To(Equal([]telem.TimeRange{
							(1 * telem.SecondTS).Range(11 * telem.SecondTS),
							(11 * telem.SecondTS).Range(15 * telem.SecondTS),
						}))
						Expect(data).To(Equal([][]byte{
							{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11},
							{12, 13, 14, 15},
						}))
					},
				)
			})
			Describe("CheckFileSizeAndMaybeSwitchFile", func() {
				Context("No preset end", func() {
					It(
						"Should start writing to a new file when one file is full",
						func(ctx SpecContext) {
							fs2 := openFS()
							db2 := MustSucceed(domain.Open(domain.Config{
								FS:              fs2,
								FileSize:        10 * telem.Byte,
								Instrumentation: PanicLogger(),
							}))

							By("Writing some telemetry")
							w := MustSucceed(
								db2.OpenWriter(
									ctx,
									domain.WriterConfig{Start: 1 * telem.SecondTS},
								),
							)
							Expect(w.Write([]byte{1, 2, 3, 4, 5})).To(Equal(5))
							l := MustSucceed(fs2.List(""))
							l = lo.Filter(l, func(item os.FileInfo, _ int) bool {
								return item.Name() != "counter.domain" &&
									item.Name() != "index.domain" &&
									item.Name() != "tombstone.domain"
							})
							Expect(l).To(HaveLen(1))
							Expect(l[0].Size()).To(Equal(int64(telem.Byte * 5)))
							Expect(
								w.CommitPrefix(ctx, 5*telem.SecondTS+1, w.Len(), nil),
							).To(Succeed())

							By(
								"Asserting that it should not switch file when the file is not oversize",
							)
							Expect(w.Write([]byte{6, 7, 8, 9, 10, 11})).To(Equal(6))
							l = MustSucceed(fs2.List(""))
							l = lo.Filter(l, func(item os.FileInfo, _ int) bool {
								return item.Name() != "counter.domain" &&
									item.Name() != "index.domain" &&
									item.Name() != "tombstone.domain"
							})
							Expect(l).To(HaveLen(1))
							Expect(l[0].Size()).To(Equal(int64(telem.Byte * 11)))
							Expect(
								w.CommitPrefix(ctx, 11*telem.SecondTS+1, w.Len(), nil),
							).To(Succeed())

							By(
								"Asserting that it should switch files when the file is oversize",
							)
							Expect(w.Write([]byte{21, 22, 23})).To(Equal(3))
							Expect(
								w.CommitPrefix(ctx, 23*telem.SecondTS+1, w.Len(), nil),
							).To(Succeed())
							l = MustSucceed(fs2.List(""))
							l = lo.Filter(l, func(item os.FileInfo, _ int) bool {
								return item.Name() != "counter.domain" &&
									item.Name() != "index.domain" &&
									item.Name() != "tombstone.domain"
							})
							Expect(l).To(HaveLen(2))
							sizes := lo.Map(
								l,
								func(info os.FileInfo, _ int) (sz int64) { return info.Size() },
							)
							Expect(
								sizes,
							).To(ConsistOf(int64(telem.Byte*11), int64(telem.Byte*3)))

							By("Asserting the data is stored as expected")
							i := db2.OpenIterator(domain.IterRange(telem.TimeRangeMax))
							Expect(i.SeekFirst(ctx)).To(BeTrue())
							Expect(
								i.TimeRange(),
							).To(Equal((1 * telem.SecondTS).Range(11*telem.SecondTS + 1)))
							Expect(i.Size()).To(Equal(telem.Byte * 11))

							Expect(i.Next()).To(BeTrue())
							Expect(
								i.TimeRange(),
							).To(Equal((11*telem.SecondTS + 1).Range(23*telem.SecondTS + 1)))
							Expect(i.Size()).To(Equal(telem.Byte * 3))

							By("Closing resources")
							Expect(i.Close()).To(Succeed())
							Expect(w.Close()).To(Succeed())
							Expect(db2.Close()).To(Succeed())
						},
					)

					It(
						"Should not commit before the previous commit when switching files",
						func(ctx SpecContext) {
							db2 := MustOpen(domain.Open(domain.Config{
								FS:              openFS(),
								FileSize:        10 * telem.Byte,
								Instrumentation: PanicLogger(),
							}))
							w := MustOpen(db2.OpenWriter(
								ctx,
								domain.WriterConfig{Start: 1 * telem.SecondTS},
							))
							MustSucceed(w.Write([]byte{1, 2, 3, 4, 5}))
							Expect(
								w.CommitPrefix(ctx, 20*telem.SecondTS, w.Len(), nil),
							).To(Succeed())
							MustSucceed(w.Write([]byte{6, 7, 8, 9, 10, 11, 12, 13}))
							Expect(
								w.CommitPrefix(ctx, 15*telem.SecondTS, w.Len(), nil),
							).
								To(MatchError(validate.ErrValidation))
							Expect(w.Close()).To(Succeed())
							Expect(db2.Close()).To(Succeed())
						},
					)

					It(
						"Should work when the file size exceeds the limit by just 1",
						func(ctx SpecContext) {
							fs2 := openFS()
							db2 := MustSucceed(domain.Open(domain.Config{
								FS:              fs2,
								FileSize:        5 * telem.Byte,
								Instrumentation: PanicLogger(),
							}))

							By("Writing some telemetry")
							w := MustSucceed(
								db2.OpenWriter(
									ctx,
									domain.WriterConfig{Start: 1 * telem.SecondTS},
								),
							)
							Expect(w.Write([]byte{1, 2, 3, 4, 5})).To(Equal(5))
							l := MustSucceed(fs2.List(""))
							l = lo.Filter(l, func(item os.FileInfo, _ int) bool {
								return item.Name() != "counter.domain" &&
									item.Name() != "index.domain" &&
									item.Name() != "tombstone.domain"
							})
							Expect(l).To(HaveLen(1))
							Expect(l[0].Size()).To(Equal(int64(telem.Byte * 5)))
							Expect(
								w.CommitPrefix(ctx, 5*telem.SecondTS+1, w.Len(), nil),
							).To(Succeed())

							By(
								"Asserting that it should switch files when the file is oversize",
							)
							Expect(w.Write([]byte{21, 22, 23})).To(Equal(3))
							Expect(
								w.CommitPrefix(ctx, 23*telem.SecondTS+1, w.Len(), nil),
							).To(Succeed())
							l = MustSucceed(fs2.List(""))
							l = lo.Filter(l, func(item os.FileInfo, _ int) bool {
								return item.Name() != "counter.domain" &&
									item.Name() != "index.domain" &&
									item.Name() != "tombstone.domain"
							})
							Expect(l).To(HaveLen(2))
							Expect(
								lo.Map(
									l,
									func(info os.FileInfo, _ int) (sz int64) { return info.Size() },
								),
							).To(ConsistOf(int64(5), int64(3)))

							By("Asserting the data is stored as expected")
							i := db2.OpenIterator(domain.IterRange(telem.TimeRangeMax))
							Expect(i.SeekFirst(ctx)).To(BeTrue())
							Expect(
								i.TimeRange(),
							).To(Equal((1 * telem.SecondTS).Range(5*telem.SecondTS + 1)))
							Expect(i.Size()).To(Equal(telem.Byte * 5))

							Expect(i.Next()).To(BeTrue())
							Expect(
								i.TimeRange(),
							).To(Equal((5*telem.SecondTS + 1).Range(23*telem.SecondTS + 1)))
							Expect(i.Size()).To(Equal(telem.Byte * 3))

							By("Closing resources")
							Expect(i.Close()).To(Succeed())
							Expect(w.Close()).To(Succeed())
							Expect(db2.Close()).To(Succeed())
						},
					)
				})

				Context("With preset end", func() {
					It(
						"Should start writing to a new file when one file is full",
						func(ctx SpecContext) {
							fs2 := openFS()
							db2 := MustSucceed(domain.Open(domain.Config{
								FS:              fs2,
								FileSize:        10 * telem.Byte,
								Instrumentation: PanicLogger(),
							}))

							By("Writing some telemetry")
							w := MustSucceed(
								db2.OpenWriter(
									ctx,
									domain.WriterConfig{
										Start: 1 * telem.SecondTS,
										End:   100 * telem.SecondTS,
									},
								),
							)
							Expect(w.Write([]byte{1, 2, 3, 4, 5})).To(Equal(5))
							Expect(
								w.CommitPrefix(ctx, 5*telem.SecondTS+1, w.Len(), nil),
							).To(Succeed())
							l := filterDataFiles(MustSucceed(fs2.List("")))
							Expect(l).To(HaveLen(1))
							Expect(l[0].Size()).To(Equal(int64(telem.Byte * 5)))

							By(
								"Asserting that it should not switch file when the file is not oversize",
							)
							Expect(w.Write([]byte{6, 7, 8, 9, 10, 11})).To(Equal(6))
							l = filterDataFiles(MustSucceed(fs2.List("")))
							Expect(l).To(HaveLen(1))
							Expect(l[0].Size()).To(Equal(int64(telem.Byte * 11)))
							Expect(
								w.CommitPrefix(ctx, 11*telem.SecondTS+1, w.Len(), nil),
							).To(Succeed())

							By(
								"Asserting that it should switch files when the file is oversize",
							)
							Expect(w.Write([]byte{21, 22, 23})).To(Equal(3))
							Expect(
								w.CommitPrefix(ctx, 23*telem.SecondTS+1, w.Len(), nil),
							).To(Succeed())
							l = filterDataFiles(MustSucceed(fs2.List("")))
							Expect(l).To(HaveLen(2))
							Expect(
								fileSizes(l),
							).To(ConsistOf(telem.Byte*11, telem.Byte*3))

							By("Asserting the data is stored as expected")
							i := db2.OpenIterator(domain.IterRange(telem.TimeRangeMax))
							Expect(i.SeekFirst(ctx)).To(BeTrue())
							Expect(
								i.TimeRange(),
							).To(Equal((1 * telem.SecondTS).Range(11*telem.SecondTS + 1)))
							Expect(i.Size()).To(Equal(telem.Byte * 11))

							Expect(i.Next()).To(BeTrue())
							Expect(
								i.TimeRange(),
							).To(Equal((11*telem.SecondTS + 1).Range(100 * telem.SecondTS)))
							Expect(i.Size()).To(Equal(telem.Byte * 3))

							By("Closing resources")
							Expect(i.Close()).To(Succeed())
							Expect(w.Close()).To(Succeed())
							Expect(db2.Close()).To(Succeed())
						},
					)
				})
			})
			Describe("End Validation", func() {
				It("Should not open a writer with an end before its start",
					func(ctx SpecContext) {
						Expect(db.OpenWriter(ctx, domain.WriterConfig{
							Start: 20 * telem.SecondTS,
							End:   10 * telem.SecondTS,
						})).Error().To(SatisfyAll(
							MatchError(validate.ErrValidation),
							MatchError(ContainSubstring("end timestamp")),
						))
					})
				Context("No domain overlap", func() {
					It("Should successfully commit", func(ctx SpecContext) {
						w := MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{
							Start: 10 * telem.SecondTS,
						}))
						MustSucceed(w.Write([]byte{1, 2, 3, 4, 5, 6}))
						Expect(
							w.CommitPrefix(ctx, 20*telem.SecondTS, w.Len(), nil),
						).To(Succeed())
						Expect(w.Close()).To(Succeed())
					})
				})
				Context("TimeRange overlap", func() {
					It("Should fail to commit", func(ctx SpecContext) {
						w := MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{
							Start: 10 * telem.SecondTS,
						}))
						MustSucceed(w.Write([]byte{1, 2, 3, 4, 5, 6}))
						Expect(
							w.CommitPrefix(ctx, 20*telem.SecondTS, w.Len(), nil),
						).To(Succeed())
						Expect(w.Close()).To(Succeed())
						w = MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{
							Start: 4 * telem.SecondTS,
						}))
						MustSucceed(w.Write([]byte{1, 2, 3, 4, 5, 6}))
						Expect(
							w.CommitPrefix(ctx, 15*telem.SecondTS, w.Len(), nil),
						).To(MatchError(domain.ErrWriteConflict))
						Expect(w.Close()).To(Succeed())
					})
					It(
						"Should fail to commit an update to a writer",
						func(ctx SpecContext) {
							w := MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{
								Start: 10 * telem.SecondTS,
							}))
							MustSucceed(w.Write([]byte{1, 2, 3, 4, 5, 6}))
							Expect(
								w.CommitPrefix(ctx, 20*telem.SecondTS, w.Len(), nil),
							).To(Succeed())
							Expect(w.Close()).To(Succeed())
							w = MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{
								Start: 4 * telem.SecondTS,
							}))
							MustSucceed(w.Write([]byte{1, 2, 3, 4}))
							Expect(
								w.CommitPrefix(ctx, 8*telem.SecondTS, w.Len(), nil),
							).To(Succeed())
							Expect(
								w.CommitPrefix(ctx, 15*telem.SecondTS, w.Len(), nil),
							).To(MatchError(domain.ErrWriteConflict))
							Expect(w.Close()).To(Succeed())
						},
					)
				})
				Context("Writing past preset end", func() {
					It("Should fail to commit", func(ctx SpecContext) {
						w := MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{
							Start: 10 * telem.SecondTS,
							End:   20 * telem.SecondTS,
						}))
						MustSucceed(w.Write([]byte{1, 2, 3, 4, 5, 6}))
						Expect(
							w.CommitPrefix(ctx, 30*telem.SecondTS, w.Len(), nil),
						).To(MatchError(ContainSubstring("commit timestamp %s cannot be greater than preset end timestamp %s", 30*telem.SecondTS, 20*telem.SecondTS)))
						Expect(w.Close()).To(Succeed())
					})
				})
				Context("Commit at start", func() {
					It(
						"Should fail to commit if data was written",
						func(ctx SpecContext) {
							w := MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{
								Start: 10 * telem.SecondTS,
							}))
							MustSucceed(w.Write([]byte{1, 2, 3, 4, 5, 6}))
							Expect(
								w.CommitPrefix(ctx, 10*telem.SecondTS, w.Len(), nil),
							).To(MatchError(validate.ErrValidation))
							Expect(w.Close()).To(Succeed())
						},
					)
					It(
						"Should not fail to commit if no data was written",
						func(ctx SpecContext) {
							w := MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{
								Start: 10 * telem.SecondTS,
							}))
							Expect(
								w.CommitPrefix(ctx, 10*telem.SecondTS, w.Len(), nil),
							).To(Succeed())
							Expect(w.Close()).To(Succeed())
						},
					)
				})
				Context("Commit before start", func() {
					It("Should fail to commit", func(ctx SpecContext) {
						w := MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{
							Start: 10 * telem.SecondTS,
						}))
						MustSucceed(w.Write([]byte{1, 2, 3, 4, 5, 6}))
						Expect(
							w.CommitPrefix(ctx, 5*telem.SecondTS, w.Len(), nil),
						).To(MatchError(validate.ErrValidation))
						Expect(w.Close()).To(Succeed())
					})
				})
				Describe("End of one domain is the start of another", func() {
					It("Should successfully commit", func(ctx SpecContext) {
						w := MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{
							Start: 10 * telem.SecondTS,
						}))
						MustSucceed(w.Write([]byte{1, 2, 3, 4, 5, 6}))
						Expect(
							w.CommitPrefix(ctx, 20*telem.SecondTS, w.Len(), nil),
						).To(Succeed())
						Expect(w.Close()).To(Succeed())
						w = MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{
							Start: 20 * telem.SecondTS,
						}))
						MustSucceed(w.Write([]byte{1, 2, 3, 4, 5, 6}))
						Expect(
							w.CommitPrefix(ctx, 30*telem.SecondTS, w.Len(), nil),
						).To(Succeed())
						Expect(w.Close()).To(Succeed())
					})
				})
				Context("Multi Commit", func() {
					It(
						"Should correctly commit a writer multiple times",
						func(ctx SpecContext) {
							w := MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{
								Start: 10 * telem.SecondTS,
							}))
							MustSucceed(w.Write([]byte{1, 2, 3, 4, 5, 6}))
							Expect(
								w.CommitPrefix(ctx, 20*telem.SecondTS, w.Len(), nil),
							).To(Succeed())
							MustSucceed(w.Write([]byte{1, 2, 3, 4, 5, 6}))
							Expect(
								w.CommitPrefix(ctx, 30*telem.SecondTS, w.Len(), nil),
							).To(Succeed())
							Expect(w.Close()).To(Succeed())
						},
					)
					Context("Commit before previous commit", func() {
						It("Should fail to commit", func(ctx SpecContext) {
							w := MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{
								Start: 10 * telem.SecondTS,
							}))
							MustSucceed(w.Write([]byte{1, 2, 3, 4, 5, 6}))
							Expect(
								w.CommitPrefix(ctx, 15*telem.SecondTS, w.Len(), nil),
							).To(Succeed())
							Expect(
								w.CommitPrefix(ctx, 14*telem.SecondTS, w.Len(), nil),
							).To(MatchError(validate.ErrValidation))
							Expect(w.Close()).To(Succeed())
						})
					})
				})
				Context("Concurrent Writes", func() {
					It(
						"Should fail to commit all but one of the writes",
						func(ctx SpecContext) {
							writerCount := 20
							errors := make([]error, writerCount)
							writers := make([]*domain.Writer, writerCount)
							var wg sync.WaitGroup
							wg.Add(writerCount)
							for i := range writerCount {
								writers[i] = MustSucceed(
									db.OpenWriter(ctx, domain.WriterConfig{
										Start: 10 * telem.SecondTS,
									}),
								)
							}
							for i, w := range writers {
								go func(i int, w *domain.Writer) {
									defer wg.Done()
									MustSucceed(w.Write([]byte{1, 2, 3, 4, 5, 6}))
									errors[i] = w.CommitPrefix(
										ctx,
										15*telem.SecondTS,
										w.Len(),
										nil,
									)
									Expect(w.Close()).To(Succeed())
								}(i, w)
							}
							wg.Wait()

							occurred := lo.Filter(errors, func(err error, i int) bool {
								return err != nil
							})
							Expect(occurred).To(HaveLen(writerCount - 1))
							for _, err := range occurred {
								Expect(err).To(MatchError(domain.ErrWriteConflict))
							}
						},
					)
				})
			})
			Describe("AutoPersist", func() {
				It(
					"Should persist to disk every subsequent call after the set time interval",
					func(ctx SpecContext) {
						By(
							"Replacing the DB with a recorder-wrapped FS and a test clock",
						)
						Expect(db.Close()).To(Succeed())
						rec := NewRecorder(fs)
						clock := timetestutil.NewClock(time.Unix(0, 0))
						db = MustOpen(domain.Open(domain.Config{
							FS:              rec,
							Instrumentation: PanicLogger(),
							Clock:           clock,
						}))

						By("Opening a writer")
						w := MustSucceed(
							db.OpenWriter(
								ctx,
								domain.WriterConfig{
									Start:                    10 * telem.SecondTS,
									AutoIndexPersistInterval: 50 * telem.Millisecond,
								},
							),
						)

						By("Writing some data and committing it right after")
						rec.Reset()
						MustSucceed(w.Write([]byte{6, 7, 8, 9, 10}))
						Expect(
							w.CommitPrefix(ctx, 20*telem.SecondTS+1, w.Len(), nil),
						).To(Succeed())

						MustSucceed(w.Write([]byte{11, 12, 13, 14, 15}))
						Expect(
							w.CommitPrefix(ctx, 25*telem.SecondTS+1, w.Len(), nil),
						).To(Succeed())

						By(
							"Asserting the in-interval commits did not write the index file",
						)
						Expect(
							rec.Count(
								MatchOp(OpWrite, OpWriteAt),
								MatchName("index.domain"),
							),
						).
							To(BeZero())

						By(
							"Asserting a commit just before the interval does not persist",
						)
						clock.Advance(49 * time.Millisecond)
						MustSucceed(w.Write([]byte{16, 17}))
						Expect(
							w.CommitPrefix(ctx, 27*telem.SecondTS+1, w.Len(), nil),
						).To(Succeed())
						Expect(
							rec.Count(
								MatchOp(OpWrite, OpWriteAt),
								MatchName("index.domain"),
							),
						).
							To(BeZero())

						clock.Advance(time.Millisecond)
						rec.Reset()
						MustSucceed(w.Write([]byte{18, 19, 20}))
						Expect(
							w.CommitPrefix(ctx, 30*telem.SecondTS+1, w.Len(), nil),
						).To(Succeed())

						By("Asserting the post-interval commit wrote the index file")
						Expect(
							rec.Count(
								MatchOp(OpWrite, OpWriteAt),
								MatchName("index.domain"),
							),
						).
							To(BeNumerically(">", 0))

						f := MustSucceed(rec.Open("index.domain", os.O_RDONLY))
						p := extractPointer(f)
						Expect(p.End).To(Equal(30*telem.SecondTS + 1))
						Expect(p.length).To(Equal(uint32(15)))

						Expect(f.Close()).To(Succeed())
						Expect(w.Close()).To(Succeed())
					},
				)

				It(
					"Should persist to disk every time when the interval is set to always persist",
					func(ctx SpecContext) {
						By("Opening a writer")
						w := MustSucceed(
							db.OpenWriter(
								ctx,
								domain.WriterConfig{
									Start: 10 * telem.SecondTS,
									// -1 persists every commit. 0 takes the 1s default.
									AutoIndexPersistInterval: -1,
								},
							),
						)

						By("Writing some data and committing it")
						MustSucceed(w.Write([]byte{1, 2, 3, 4, 5}))
						Expect(
							w.CommitPrefix(ctx, 15*telem.SecondTS+1, w.Len(), nil),
						).To(Succeed())

						By("Asserting that the previous commit has been persisted")
						f := MustSucceed(fs.Open("index.domain", os.O_RDONLY))
						p := extractPointer(f)
						Expect(f.Close()).To(Succeed())
						Expect(p.End).To(Equal(15*telem.SecondTS + 1))
						Expect(p.length).To(Equal(uint32(5)))

						By(
							"Writing some data and committing it with auto persist right after",
						)
						MustSucceed(w.Write([]byte{6, 7, 8, 9, 10}))
						Expect(
							w.CommitPrefix(ctx, 20*telem.SecondTS+1, w.Len(), nil),
						).To(Succeed())

						By("Asserting that the previous commit has been persisted")
						f = MustSucceed(fs.Open("index.domain", os.O_RDONLY))
						p = extractPointer(f)
						Expect(f.Close()).To(Succeed())
						Expect(p.End).To(Equal(20*telem.SecondTS + 1))
						Expect(p.length).To(Equal(uint32(10)))

						By(
							"Writing some data and committing it with auto persist right after",
						)
						MustSucceed(w.Write([]byte{11, 12, 13, 14, 15}))
						Expect(
							w.CommitPrefix(ctx, 25*telem.SecondTS+1, w.Len(), nil),
						).To(Succeed())

						By(
							"Asserting that the previous commits have not been persisted",
						)
						f = MustSucceed(fs.Open("index.domain", os.O_RDONLY))
						p = extractPointer(f)
						Expect(f.Close()).To(Succeed())
						Expect(p.End).To(Equal(25*telem.SecondTS + 1))
						Expect(p.length).To(Equal(uint32(15)))

						Expect(w.Close()).To(Succeed())
					},
				)

				It(
					"Should persist any unpersisted, but committed (stranded) data on close",
					func(ctx SpecContext) {
						By("Opening a writer")
						w := MustSucceed(
							db.OpenWriter(
								ctx,
								domain.WriterConfig{
									Start:                    10 * telem.SecondTS,
									AutoIndexPersistInterval: 10 * telem.Second,
								},
							),
						)

						By("Writing some data and committing it")
						MustSucceed(w.Write([]byte{1, 2, 3, 4, 5}))
						Expect(
							w.CommitPrefix(ctx, 15*telem.SecondTS+1, w.Len(), nil),
						).To(Succeed())

						By("Writing some data and committing it")
						MustSucceed(w.Write([]byte{6, 7, 8, 9, 10}))
						Expect(
							w.CommitPrefix(ctx, 20*telem.SecondTS+1, w.Len(), nil),
						).To(Succeed())

						By("Closing the writer")
						Expect(w.Close()).To(Succeed())

						By("Asserting that the commit has been persisted")
						f := MustSucceed(fs.Open("index.domain", os.O_RDONLY))
						p := extractPointer(f)
						Expect(f.Close()).To(Succeed())
						Expect(p.End).To(Equal(20*telem.SecondTS + 1))
						Expect(p.length).To(Equal(uint32(10)))

						Expect(w.Close()).To(Succeed())
					},
				)

				It(
					"Should always persist if auto commit is not enabled, no matter the interval",
					func(ctx SpecContext) {
						By("Opening a writer")
						w := MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{
							Start:                    10 * telem.SecondTS,
							AutoIndexPersistInterval: 1 * telem.Hour,
							EnableAutoCommit:         new(false),
						}))

						By("Writing some data and committing it")
						MustSucceed(w.Write([]byte{1, 2, 3, 4, 5}))
						Expect(
							w.CommitPrefix(ctx, 15*telem.SecondTS+1, w.Len(), nil),
						).To(Succeed())

						By("Writing some data and committing it")
						MustSucceed(w.Write([]byte{6, 7, 8, 9, 10}))
						Expect(
							w.CommitPrefix(ctx, 20*telem.SecondTS+1, w.Len(), nil),
						).To(Succeed())

						By("Asserting that the commit has been persisted")
						f := MustSucceed(fs.Open("index.domain", os.O_RDONLY))
						p := extractPointer(f)
						Expect(f.Close()).To(Succeed())
						Expect(p.End).To(Equal(20*telem.SecondTS + 1))
						Expect(p.length).To(Equal(uint32(10)))

						By("Closing the writer")
						Expect(w.Close()).To(Succeed())
					},
				)

				It(
					"Should not write the index file on commits within the persist interval",
					func(ctx SpecContext) {
						Expect(db.Close()).To(Succeed())
						rec := NewRecorder(fs)
						db = MustOpen(domain.Open(domain.Config{
							FS:              rec,
							FileSize:        1 * telem.Megabyte,
							Instrumentation: PanicLogger(),
						}))

						w := MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{
							Start:                    100 * telem.SecondTS,
							AutoIndexPersistInterval: 1 * telem.Hour,
						}))
						rec.Reset()

						MustSucceed(w.Write([]byte{1, 2, 3, 4, 5}))
						Expect(
							w.CommitPrefix(ctx, 110*telem.SecondTS+1, w.Len(), nil),
						).To(Succeed())
						MustSucceed(w.Write([]byte{6, 7, 8, 9, 10}))
						Expect(
							w.CommitPrefix(ctx, 120*telem.SecondTS+1, w.Len(), nil),
						).To(Succeed())
						// Within the persist interval, the index file should not be
						// touched by commits. Snapshot the count before Close since
						// Close itself flushes any unpersisted state.
						indexWrites := rec.Count(
							MatchOp(OpWrite, OpWriteAt),
							MatchName("index.domain"),
						)
						Expect(w.Close()).To(Succeed())
						Expect(indexWrites).To(BeZero())
					},
				)
			})
			Describe("Close", func() {
				It(
					"Should not allow operations on a closed writer",
					func(ctx SpecContext) {
						w := MustSucceed(
							db.OpenWriter(
								ctx,
								domain.WriterConfig{Start: 10 * telem.SecondTS},
							),
						)
						Expect(w.Close()).To(Succeed())
						Expect(
							w.CommitPrefix(ctx, telem.TimeStampMax, w.Len(), nil),
						).Error().
							To(MatchError(domain.ErrWriterClosed))
						Expect(
							w.Write([]byte{1, 2, 3}),
						).Error().
							To(MatchError(domain.ErrWriterClosed))
						Expect(w.Close()).To(Succeed())
					},
				)

				It(
					"Should not open a writer on a closed database",
					func(ctx SpecContext) {
						Expect(db.Close()).To(Succeed())
						Expect(db.OpenWriter(
							ctx,
							domain.WriterConfig{Start: 10 * telem.SecondTS},
						)).Error().To(MatchError(domain.ErrDBClosed))
					},
				)

				It("Should not write on a closed database", func(ctx SpecContext) {
					Expect(db.Close()).To(Succeed())
					Expect(
						testutil.WriteDomain(
							ctx,
							db,
							telem.TimeStamp(0).Range(telem.TimeStamp(1)),
							[]byte{1, 2, 3},
						),
					).To(MatchError(domain.ErrDBClosed))
				})
			})
		})
	}
})

var _ = Describe("Writer limits", func() {
	It("Should not commit data that ends past the 32-bit offset limit",
		func(ctx SpecContext) {
			db := MustOpen(domain.Open(domain.Config{
				FS:              shiftedFS{FS: xfs.NewMem(), shift: math.MaxUint32 - 2},
				Instrumentation: PanicLogger(),
			}))
			w := DeferClose(MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{
				Start: 10 * telem.SecondTS,
			})))
			MustSucceed(w.Write([]byte{1, 2, 3, 4}))
			Expect(w.CommitPrefix(ctx, 20*telem.SecondTS, w.Len(), nil)).
				To(MatchError(domain.ErrOffsetOverflow))
		})

	It(
		"Should switch files on an ended ctx while another writer waits for a descriptor",
		func(ctx SpecContext) {
			db := MustOpen(domain.Open(domain.Config{
				FS:              xfs.NewMem(),
				FileSize:        1 * telem.Byte,
				MaxDescriptors:  1,
				Instrumentation: PanicLogger(),
			}))
			w := MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{
				Start: 10 * telem.SecondTS,
			}))
			waiting := make(chan *domain.Writer, 1)
			go func() {
				defer GinkgoRecover()
				waiting <- MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{
					Start: 100 * telem.SecondTS,
				}))
			}()
			Consistently(waiting, 50*time.Millisecond).ShouldNot(Receive())
			ended, cancel := context.WithCancel(ctx)
			cancel()
			MustSucceed(w.Write([]byte{1, 2, 3, 4}))
			Expect(
				w.CommitPrefix(ended, 20*telem.SecondTS, w.Len(), nil),
			).To(Succeed())
			MustSucceed(w.Write([]byte{5, 6}))
			Expect(
				w.CommitPrefix(ended, 30*telem.SecondTS, w.Len(), nil),
			).To(Succeed())
			Expect(waiting).ToNot(Receive())
			Expect(w.Close()).To(Succeed())
			var other *domain.Writer
			Eventually(waiting).Should(Receive(&other))
			Expect(other.Close()).To(Succeed())
		},
	)

	DescribeTable("Should free the place of a writer whose file switch fails",
		func(ctx SpecContext, fault FaultyFSOption) {
			fs := WrapFaultyFS(xfs.NewMem())
			db := MustOpen(domain.Open(domain.Config{
				FS:              fs,
				FileSize:        1 * telem.Byte,
				MaxDescriptors:  1,
				Instrumentation: PanicLogger(),
			}))
			w := MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{
				Start: 10 * telem.SecondTS,
			}))
			MustSucceed(w.Write([]byte{1, 2, 3, 4}))
			fs.SetOptions(fault)
			Expect(w.CommitPrefix(ctx, 20*telem.SecondTS, w.Len(), nil)).
				To(MatchError(ErrFault))
			fs.SetOptions()
			Expect(w.Write([]byte{5})).Error().To(MatchError(domain.ErrWriterClosed))
			Expect(w.Close()).To(Succeed())

			opened := make(chan *domain.Writer, 2)
			open := func(start telem.TimeStamp) {
				GinkgoHelper()
				defer GinkgoRecover()
				opened <- MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{
					Start: start,
				}))
			}
			var next *domain.Writer
			go open(100 * telem.SecondTS)
			Eventually(opened).Should(Receive(&next))
			go open(200 * telem.SecondTS)
			Consistently(opened, 50*time.Millisecond).
				ShouldNot(Receive(), "the failed switch freed one place")
			Expect(next.Close()).To(Succeed())
			Eventually(opened).Should(Receive(&next))
			Expect(next.Close()).To(Succeed())
		},
		Entry("in the close of the full file", WithFailClose("1.domain")),
		Entry("in the size lookup of the current file", WithFailStat("1.domain")),
	)

	It("Should close a writer whose file switch reaches the file limit",
		func(ctx SpecContext) {
			fs := xfs.NewMem()
			createCounter(fs, math.MaxUint16-1)
			db := MustOpen(domain.Open(domain.Config{
				FS:              fs,
				FileSize:        1 * telem.Byte,
				Instrumentation: PanicLogger(),
			}))
			w := MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{
				Start: 10 * telem.SecondTS,
			}))
			MustSucceed(w.Write([]byte{1, 2, 3, 4}))
			Expect(
				w.CommitPrefix(ctx, 20*telem.SecondTS, w.Len(), nil),
			).To(MatchError(domain.ErrFileLimit))
			Expect(w.Close()).To(Succeed())
			Expect(w.Write([]byte{5})).Error().To(MatchError(domain.ErrWriterClosed))
		})
})
