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
	"testing"
	"time"

	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

func withIndexGroupDB(
	t *testing.T,
	dir string,
	opts []cesium.Option,
	use func(*cesium.DB),
) {
	t.Helper()
	ctx, g := t.Context(), NewWithT(t)
	db, err := cesium.Open(ctx, dir, opts...)
	g.Expect(err).NotTo(HaveOccurred())
	run, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- db.Run(run) }()
	defer func() {
		stop()
		g.Eventually(done, 5*time.Second).Should(Receive(BeNil()))
		g.Expect(db.Close(ctx)).To(Succeed())
	}()
	use(db)
}

func createIndexGroup(t *testing.T, db *cesium.DB) {
	t.Helper()
	NewWithT(t).Expect(db.CreateChannel(t.Context(),
		cesium.Channel{Key: 10, IsIndex: true, DataType: telem.TimestampT},
		cesium.Channel{Key: 11, Index: 10, DataType: telem.Float32T},
	)).To(Succeed())
}

func indexGroup(keys ...uint32) cesium.WriterConfig {
	return cesium.WriterConfig{Groups: []cesium.Group{{Index: 10, Keys: keys}}}
}

func checkOldIndexGroup(t *testing.T, db *cesium.DB, cfg cesium.WriterConfig) {
	t.Helper()
	ctx, g := t.Context(), NewWithT(t)
	rejected, err := db.OpenWriter(ctx, cfg)
	g.Expect(rejected).To(BeNil())
	g.Expect(errors.Is(err, validate.ErrValidation)).To(BeTrue())
	field, ok := errors.AsType[validate.PathError](err)
	g.Expect(ok).To(BeTrue())
	g.Expect(field.Path).To(Equal([]string{"groups"}))
	g.Expect(err).
		To(MatchError(ContainSubstring("groups require the pointer log")))
}

func TestIndexGroupReopen(t *testing.T) {
	for _, layout := range []string{"memory", "disk", "old"} {
		t.Run(layout, func(t *testing.T) {
			ctx, g := t.Context(), NewWithT(t)
			dir := t.TempDir()
			var opts []cesium.Option
			if layout != "old" {
				opts = append(opts, cesium.WithPointerLog())
			}
			if layout != "disk" {
				opts = append(opts, cesium.WithFS(fs.NewMem()))
			}
			withIndexGroupDB(t, dir, opts, func(db *cesium.DB) {
				createIndexGroup(t, db)
				cfg := indexGroup(11, 10, 11)
				base := cesium.WriterConfig{
					Groups: []cesium.Group{{Index: 90, Keys: []uint32{90}}},
				}
				if layout == "old" {
					checkOldIndexGroup(t, db, cfg)
					base = cesium.WriterConfig{}
					cfg = cesium.WriterConfig{Channels: []uint32{11, 10, 11}, Clock: 10}
				}
				w, err := db.OpenWriter(ctx, base, cfg)
				g.Expect(err).NotTo(HaveOccurred())
				_, skip, err := w.Write(
					ctx,
					telem.MultiFrame([]uint32{11, 10}, []telem.Series{
						telem.NewSeriesV[float32](
							3,
							5,
						),
						telem.NewSeriesV[telem.TimeStamp](100, 200),
					}),
					nil,
				)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(skip).To(BeFalse())
				end, skip, err := w.Commit(ctx, nil)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(skip).To(BeFalse())
				g.Expect(end).To(Equal(telem.TimeStamp(201)))
				g.Expect(w.Sync(ctx)).To(Succeed())
				g.Expect(w.Close(ctx)).To(Succeed())
				if layout != "old" {
					g.Expect(cfg).To(Equal(indexGroup(11, 10, 11)))
					g.Expect(base.Groups[0].Index).To(Equal(uint32(90)))
				}
			})
			withIndexGroupDB(t, dir, opts, func(db *cesium.DB) {
				got, err := db.Read(ctx, telem.TimeRange{Start: 1, End: 300}, 10, 11)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(got.Get(10).Data()).
					To(Equal(telem.NewSeriesV[telem.TimeStamp](100, 200).Data))
				g.Expect(got.Get(11).Data()).
					To(Equal(telem.NewSeriesV[float32](3, 5).Data))
			})
		})
	}
}

func TestIndexGroupValidation(t *testing.T) {
	legacy := cesium.WriterConfig{Channels: []uint32{10}, Clock: 10}
	noIndex := indexGroup(10)
	noIndex.Groups[0].Index = 0
	multiple := indexGroup(10)
	multiple.Groups = append(
		multiple.Groups,
		cesium.Group{Index: 20, Keys: []uint32{20}},
	)
	for _, tc := range []struct {
		name      string
		base, cfg cesium.WriterConfig
		path      string
	}{
		{"missing", cesium.WriterConfig{}, cesium.WriterConfig{}, "channels"},
		{"mixed", legacy, indexGroup(10), "groups"},
		{"clock", indexGroup(10), cesium.WriterConfig{Clock: 10}, "groups"},
		{"channels", indexGroup(10), cesium.WriterConfig{Channels: []uint32{10}}, "groups"},
		{"zero index", indexGroup(10), noIndex, "groups.index"},
		{"multiple", indexGroup(10), multiple, "groups"},
		{"empty keys", indexGroup(10), indexGroup(), "groups.keys"},
		{"zero key", indexGroup(10), indexGroup(10, 0), "groups.keys"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, g := t.Context(), NewWithT(t)
			opts := []cesium.Option{cesium.WithFS(fs.NewMem()), cesium.WithPointerLog()}
			withIndexGroupDB(t, "index", opts, func(db *cesium.DB) {
				createIndexGroup(t, db)
				w, err := db.OpenWriter(ctx, tc.base, tc.cfg)
				if w != nil {
					g.Expect(w.Close(ctx)).To(Succeed())
				}
				g.Expect(w).To(BeNil())
				g.Expect(errors.Is(err, validate.ErrValidation)).To(BeTrue())
				g.Expect(err).To(MatchError(ContainSubstring(tc.path)))
			})
		})
	}
}

func TestIndexGroupStoredStamps(t *testing.T) {
	ctx, g := t.Context(), NewWithT(t)
	opts := []cesium.Option{cesium.WithFS(fs.NewMem()), cesium.WithPointerLog()}
	withIndexGroupDB(t, "index", opts, func(db *cesium.DB) {
		createIndexGroup(t, db)
		legacy, want := db.OpenWriter(
			ctx,
			cesium.WriterConfig{Channels: []uint32{11}, Clock: 10},
		)
		g.Expect(legacy).To(BeNil())
		g.Expect(errors.Is(want, validate.ErrValidation)).To(BeTrue())
		g.Expect(want).To(MatchError(ContainSubstring("index not written")))
		rejected, err := db.OpenWriter(ctx, indexGroup(11))
		g.Expect(rejected).To(BeNil())
		g.Expect(errors.Is(err, validate.ErrValidation)).To(BeTrue())
		g.Expect(err).To(MatchError(want.Error()))
		auto := cesium.WriterConfig{EnableAutoCommit: new(true)}
		idx, err := db.OpenWriter(ctx, indexGroup(10), auto)
		g.Expect(err).NotTo(HaveOccurred())
		_, _, err = idx.Write(
			ctx,
			telem.UnaryFrame(uint32(10), telem.NewSeriesV[telem.TimeStamp](100)),
			nil,
		)
		g.Expect(err).NotTo(HaveOccurred())
		calls := 0
		cfg := indexGroup(11)
		cfg.Start = 100
		cfg.SyncClock = func(ctx context.Context) error {
			calls++
			return idx.Sync(ctx)
		}
		w, err := db.OpenWriter(ctx, cfg, auto)
		g.Expect(err).NotTo(HaveOccurred())
		_, _, err = w.Write(
			ctx,
			telem.UnaryFrame(uint32(11), telem.NewSeriesV[float32](21)),
			nil,
		)
		g.Expect(err).NotTo(HaveOccurred())
		g.Expect(w.Sync(ctx)).To(Succeed())
		g.Expect(calls).To(Equal(1))
		g.Expect(idx.Close(ctx)).To(Succeed())
		_, _, err = w.Write(ctx, telem.MultiFrame([]uint32{10, 11}, []telem.Series{
			telem.NewSeriesV[telem.TimeStamp](101), telem.NewSeriesV[float32](34),
		}), nil)
		g.Expect(err).NotTo(HaveOccurred())
		g.Expect(w.Close(ctx)).To(Succeed())
		got, err := db.Read(ctx, telem.TimeRange{Start: 99, End: 102}, 10, 11)
		g.Expect(err).NotTo(HaveOccurred())
		g.Expect(got.Get(10).Data()).
			To(Equal(telem.NewSeriesV[telem.TimeStamp](100, 101).Data))
		g.Expect(got.Get(11).Data()).To(Equal(telem.NewSeriesV[float32](21, 34).Data))
	})
}

func TestIndexGroupHandoff(t *testing.T) {
	ctx, g := t.Context(), NewWithT(t)
	opts := []cesium.Option{cesium.WithFS(fs.NewMem()), cesium.WithPointerLog()}
	withIndexGroupDB(t, "index", opts, func(db *cesium.DB) {
		createIndexGroup(t, db)
		cfg := indexGroup(10, 11)
		cfg.Start, cfg.Holder = 100, "first"
		from, err := db.OpenWriter(ctx, cfg)
		g.Expect(err).NotTo(HaveOccurred())
		cfg.Start, cfg.Holder = 200, "second"
		rejected, err := db.OpenWriter(ctx, cfg)
		g.Expect(rejected).To(BeNil())
		held, ok := errors.AsType[cesium.HeldError](err)
		g.Expect(ok).To(BeTrue())
		g.Expect(held.Holders).To(ConsistOf("first"))
		cfg.Inheriting = true
		to, err := db.OpenWriter(ctx, cfg)
		g.Expect(err).NotTo(HaveOccurred())
		g.Expect(db.Handoff(ctx, from, to)).To(Succeed())
		g.Expect(from.Close(ctx)).To(Succeed())
		_, _, err = to.Write(ctx, telem.MultiFrame([]uint32{10, 11}, []telem.Series{
			telem.NewSeriesV[telem.TimeStamp](200), telem.NewSeriesV[float32](8),
		}), nil)
		g.Expect(err).NotTo(HaveOccurred())
		end, _, err := to.Commit(ctx, nil)
		g.Expect(err).NotTo(HaveOccurred())
		g.Expect(end).To(Equal(telem.TimeStamp(201)))
		g.Expect(to.Close(ctx)).To(Succeed())
	})
}

func checkIndexHandoffError(t *testing.T, path string, err error) {
	t.Helper()
	g := NewWithT(t)
	var want error
	switch path {
	case "old":
		want = errors.Wrap(
			errors.ErrUnsupported,
			"the old layout hands off no writer",
		)
	case "clock":
		want = errors.Wrap(
			validate.ErrValidation,
			"a handoff of the writer of clock 10 writes that clock",
		)
	case "storage":
		want = errors.Wrap(
			validate.ErrValidation,
			"a handoff of the writer of clock 10 keeps whether it stores samples",
		)
	case "closed":
		want = cesium.ErrWriterClosed
	case "missing key":
		want = errors.Wrap(
			errors.ErrUnsupported,
			"the next writer of clock 10 does not write channel 11",
		)
	}
	g.Expect(err).To(MatchError(want.Error()))
	causes := []error{
		validate.ErrValidation,
		errors.ErrUnsupported,
		cesium.ErrWriterClosed,
	}
	for _, cause := range causes {
		g.Expect(errors.Is(err, cause)).To(Equal(errors.Is(want, cause)))
	}
	g.Expect(errors.Is(err, cesium.ErrHandoffRefused)).
		To(Equal(path != "clock" && path != "storage"))
}

func TestIndexGroupHandoffRefusal(t *testing.T) {
	paths := []string{"old", "clock", "storage", "closed", "failed", "missing key"}
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			ctx, g := t.Context(), NewWithT(t)
			opts := []cesium.Option{cesium.WithFS(fs.NewMem())}
			if path != "old" {
				opts = append(opts, cesium.WithPointerLog())
			}
			withIndexGroupDB(t, "refusal", opts, func(db *cesium.DB) {
				createIndexGroup(t, db)
				other := cesium.Channel{
					Key:      20,
					IsIndex:  true,
					DataType: telem.TimestampT,
				}
				g.Expect(db.CreateChannel(ctx, other)).To(Succeed())
				first := indexGroup(10, 11)
				second := indexGroup(10)
				second.Inheriting = true
				switch path {
				case "old", "clock", "closed", "failed":
					second = cesium.WriterConfig{Clock: 20, Channels: []uint32{20}}
					if path == "old" {
						first = cesium.WriterConfig{Clock: 10, Channels: []uint32{10}}
					}
				case "storage":
					second.Unstored = true
				}
				from, err := db.OpenWriter(ctx, first)
				g.Expect(err).NotTo(HaveOccurred())
				to, err := db.OpenWriter(ctx, second)
				g.Expect(err).NotTo(HaveOccurred())
				if path == "closed" {
					g.Expect(from.Close(ctx)).To(Succeed())
				}
				if path == "failed" {
					fr := telem.UnaryFrame(uint32(11), telem.NewSeriesV[float32](1))
					_, _, failed := from.Write(ctx, fr, nil)
					g.Expect(errors.Is(failed, validate.ErrValidation)).To(BeTrue())
					g.Expect(failed).
						To(MatchError(ContainSubstring("received no data for index channel")))
					err = db.Handoff(ctx, from, to)
					g.Expect(errors.Is(err, cesium.ErrHandoffRefused)).To(BeTrue())
					g.Expect(errors.Is(err, failed)).To(BeTrue())
					g.Expect(errors.Is(from.Close(ctx), failed)).To(BeTrue())
					g.Expect(to.Close(ctx)).To(Succeed())
					return
				}
				err = db.Handoff(ctx, from, to)
				checkIndexHandoffError(t, path, err)
				if path != "closed" {
					g.Expect(from.Close(ctx)).To(Succeed())
				}
				g.Expect(to.Close(ctx)).To(Succeed())
			})
		})
	}
}
