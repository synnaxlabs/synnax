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
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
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
