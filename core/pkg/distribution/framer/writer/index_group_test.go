// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer_test

import (
	"context"
	"testing"

	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

func TestIndexGroupCaller(t *testing.T) {
	for _, mode := range []struct {
		name string
		mode writer.Mode
	}{
		{"shared", writer.ModePersistStream},
		{"bounded", writer.ModePersistOnly},
		{"unstored", writer.ModeStreamOnly},
	} {
		for _, layout := range []string{"pointer", "old", "mismatch"} {
			t.Run(mode.name+"/"+layout, func(t *testing.T) {
				ctx, g := t.Context(), NewWithT(t)
				opts := []cesium.Option{cesium.WithFS(fs.NewMem())}
				if layout == "pointer" {
					opts = append(opts, cesium.WithPointerLog())
				}
				db, err := cesium.Open(ctx, "index", opts...)
				g.Expect(err).NotTo(HaveOccurred())
				run, stop := context.WithCancel(ctx)
				done := make(chan error, 1)
				go func() { done <- db.Run(run) }()
				defer func() {
					stop()
					g.Eventually(done, "5s").Should(Receive(BeNil()))
					g.Expect(db.Close(ctx)).To(Succeed())
				}()
				index, data := channel.NewKey(1, 10), channel.NewKey(1, 11)
				g.Expect(db.CreateChannel(
					ctx,
					cesium.Channel{
						Key:      uint32(index),
						IsIndex:  true,
						DataType: telem.TimestampT,
					},
					cesium.Channel{
						Key:      uint32(data),
						Index:    uint32(index),
						DataType: telem.Float32T,
					},
				)).To(Succeed())
				writes := confluence.NewStream[relay.Response](4)
				s, err := writer.NewService(writer.ServiceConfig{
					TS: db, PointerLogEnabled: new(layout != "old"),
					Writes: writes, RelayStopped: make(chan struct{}),
				})
				g.Expect(err).NotTo(HaveOccurred())
				keys := channel.Keys{data, index}
				w, err := s.Open(ctx, writer.Config{
					Mode: mode.mode, Keys: keys, Start: 100, Sync: new(true),
					EnableAutoCommit: new(false),
					ControlSubject:   control.Subject{Name: "writer"},
				})
				if layout == "mismatch" {
					if w != nil {
						g.Expect(w.Close()).To(Succeed())
					}
					g.Expect(w).To(BeNil())
					g.Expect(err).
						To(MatchError(ContainSubstring("groups require the pointer log")))
					return
				}
				g.Expect(err).NotTo(HaveOccurred())
				values := telem.NewSeriesV[float32](3, 5)
				stamps := telem.NewSeriesV[telem.TimeStamp](100, 200)
				ok, err := w.Write(frame.NewMulti(keys, []telem.Series{values, stamps}))
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(ok).To(BeTrue())
				end, ok, err := w.Commit()
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(ok).To(BeTrue())
				g.Expect(end).To(Equal(telem.TimeStamp(201)))
				g.Expect(w.Close()).To(Succeed())
				got, err := db.Read(
					ctx,
					telem.TimeRange{Start: 1, End: 300},
					uint32(data),
					uint32(index),
				)
				g.Expect(err).NotTo(HaveOccurred())
				if mode.mode == writer.ModeStreamOnly {
					g.Expect(got.Empty()).To(BeTrue())
				} else {
					g.Expect(got.Get(uint32(data)).Data()).
						To(Equal(telem.NewSeriesV[float32](3, 5).Data))
					g.Expect(got.Get(uint32(index)).Data()).
						To(Equal(telem.NewSeriesV[telem.TimeStamp](100, 200).Data))
				}
			})
		}
	}
}

func TestIndexGroupMembers(t *testing.T) {
	for _, path := range []string{"old", "handoff", "fallback"} {
		t.Run(path, func(t *testing.T) {
			ctx, g := t.Context(), NewWithT(t)
			pointer := path != "old"
			opts := []cesium.Option{cesium.WithFS(fs.NewMem())}
			if pointer {
				opts = append(opts, cesium.WithPointerLog())
			}
			db, err := cesium.Open(ctx, "members", opts...)
			g.Expect(err).NotTo(HaveOccurred())
			run, stop := context.WithCancel(ctx)
			done := make(chan error, 1)
			go func() { done <- db.Run(run) }()
			defer func() {
				stop()
				g.Eventually(done, "5s").Should(Receive(BeNil()))
				g.Expect(db.Close(ctx)).To(Succeed())
			}()
			const (
				i = (1 << 20) + 10
				a = (1 << 20) + 11
				b = (1 << 20) + 12
				j = (1 << 20) + 20
				d = (1 << 20) + 21
			)
			g.Expect(db.CreateChannel(ctx,
				cesium.Channel{Key: i, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: a, Index: i, DataType: telem.Float32T},
				cesium.Channel{Key: b, Index: i, DataType: telem.Float32T},
				cesium.Channel{Key: j, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: d, Index: j, DataType: telem.Float32T},
			)).To(Succeed())
			log, events := observer.New(zap.DebugLevel)
			logger, err := alamos.NewLogger(
				alamos.LoggerConfig{ZapLogger: zap.New(log)},
			)
			g.Expect(err).NotTo(HaveOccurred())
			svc, err := writer.NewService(writer.ServiceConfig{
				Instrumentation:   alamos.New("members", alamos.WithLogger(logger)),
				TS:                db,
				PointerLogEnabled: new(pointer),
				Writes: confluence.NewStream[relay.Response](
					32,
				),
				RelayStopped: make(chan struct{}),
			})
			g.Expect(err).NotTo(HaveOccurred())
			open := func(
				name string,
				keys, clocks channel.Keys,
				auth control.Authority,
				start telem.TimeStamp,
			) *writer.Writer {
				w, err := svc.Open(ctx, writer.Config{
					Mode:             writer.ModePersistStream,
					Keys:             keys,
					Clocks:           clocks,
					Start:            start,
					Sync:             new(true),
					EnableAutoCommit: new(false),
					ControlSubject:   control.Subject{Name: name, Key: name},
					Authorities:      []control.Authority{auth},
				})
				g.Expect(err).NotTo(HaveOccurred())
				return w
			}
			turn := func(w *writer.Writer, keys channel.Keys, stamp telem.TimeStamp) {
				series := make([]telem.Series, len(keys))
				for k, key := range keys {
					switch key {
					case i:
						series[k] = telem.NewSeriesV(stamp)
					case j:
						series[k] = telem.NewSeriesV(stamp - 1)
					default:
						series[k] = telem.NewSeriesV(
							float32(stamp) + float32(key.LocalKey()),
						)
					}
				}
				ok, err := w.Write(frame.NewMulti(keys, series))
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(ok).To(BeTrue())
				end, ok, err := w.Commit()
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(ok).To(BeTrue())
				g.Expect(end).To(Equal(stamp + 1))
			}
			all := channel.Keys{a, j, b, d, i}
			keys := all
			var clocks channel.Keys
			if pointer {
				keys = channel.Keys{a, j, b, d}
				clocks = channel.Keys{i}
			}
			first := open("first", keys, clocks, 2, 99)
			turn(first, all, 100)
			if pointer {
				other := channel.Keys{b, i, a}
				if path == "fallback" {
					other = channel.Keys{i, a}
				}
				next := open("next", other, nil, 3, 101)
				turn(next, other, 200)
				lower := writer.Config{Authorities: []control.Authority{1}}
				g.Expect(next.SetAuthority(lower)).To(Succeed())
				turn(first, all, 300)
				g.Expect(next.Close()).To(Succeed())
			} else {
				turn(first, all, 300)
			}
			g.Expect(first.Close()).To(Succeed())
			refusals := events.FilterMessage(
				"refused to hand the writer of a clock to its next holder",
			)
			if path == "fallback" {
				g.Expect(refusals.Len()).To(Equal(1))
			} else {
				g.Expect(refusals.Len()).To(BeZero())
			}
			got, err := db.Read(
				ctx,
				telem.TimeRange{Start: 90, End: 310},
				i,
				a,
				b,
				j,
				d,
			)
			g.Expect(err).NotTo(HaveOccurred())
			stamps := []telem.TimeStamp{100, 300}
			av := []float32{111, 311}
			bv := []float32{112, 312}
			if pointer {
				stamps = []telem.TimeStamp{100, 200, 300}
				av = []float32{111, 211, 311}
				if path == "handoff" {
					bv = []float32{112, 212, 312}
				}
			}
			g.Expect(got.Get(i).Data()).To(Equal(telem.NewSeriesV(stamps...).Data))
			g.Expect(got.Get(a).Data()).To(Equal(telem.NewSeriesV(av...).Data))
			g.Expect(got.Get(b).Data()).To(Equal(telem.NewSeriesV(bv...).Data))
			g.Expect(got.Get(j).Data()).
				To(Equal(telem.NewSeriesV[telem.TimeStamp](99, 299).Data))
			g.Expect(got.Get(d).Data()).
				To(Equal(telem.NewSeriesV[float32](121, 321).Data))
		})
	}
}
