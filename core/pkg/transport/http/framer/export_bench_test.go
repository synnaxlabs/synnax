// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package framer_test

import (
	"context"
	"io"
	"testing"

	"github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/gorp"
	apiframer "github.com/synnaxlabs/synnax/pkg/api/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	svcchannel "github.com/synnaxlabs/synnax/pkg/service/channel"
	svcframer "github.com/synnaxlabs/synnax/pkg/service/framer"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/transport/http/framer"
	"github.com/synnaxlabs/x/telem"
)

// openExport returns a read of samples float64 samples of one channel and its index,
// one second apart, and a function that closes its Core.
func openExport(b *testing.B, samples int) (apiframer.ReadResponse, func()) {
	b.Helper()
	gomega.RegisterTestingT(b)
	ctx := b.Context()
	node := testutil.OpenNode(ctx)
	layer, err := svclayer.Open(ctx, node)
	if err != nil {
		b.Fatal(err)
	}
	index := svcchannel.Channel{Name: "time", DataType: telem.TimestampT, IsIndex: true}
	if err = node.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return layer.Channel.NewWriter(tx).Create(ctx, &index)
	}); err != nil {
		b.Fatal(err)
	}
	data := svcchannel.Channel{
		Name:       "value",
		DataType:   telem.Float64T,
		LocalIndex: index.LocalKey,
	}
	if err = node.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return layer.Channel.NewWriter(tx).Create(ctx, &data)
	}); err != nil {
		b.Fatal(err)
	}
	keys := svcchannel.Keys{index.Key(), data.Key()}
	writeExportSamples(b, layer.Framer, keys, samples)
	res := apiframer.ReadResponse{
		Channels:   []svcchannel.Channel{data},
		Indexes:    []svcchannel.Channel{index},
		TimeRanges: []telem.TimeRange{telem.TimeRangeMax},
		OpenIterator: func(
			ctx context.Context,
			keys svcchannel.Keys,
			bounds telem.TimeRange,
			untimed svcchannel.Keys,
			contiguous bool,
		) (*svcframer.Iterator, error) {
			return layer.Framer.OpenIterator(ctx, svcframer.IteratorConfig{
				Keys:        keys,
				UntimedKeys: untimed,
				Bounds:      bounds,
				Contiguous:  contiguous,
			})
		},
		Name: func(_ context.Context, err error) error { return err },
	}
	return res, func() {
		if err := layer.Close(ctx); err != nil {
			b.Error(err)
		}
		if err := node.Close(); err != nil {
			b.Error(err)
		}
	}
}

// writeExportSamples writes samples float64 samples of keys' data channel and their
// index, one second apart.
func writeExportSamples(
	b *testing.B,
	fs *svcframer.Service,
	keys svcchannel.Keys,
	samples int,
) {
	b.Helper()
	stamps := make([]telem.TimeStamp, samples)
	values := make([]float64, samples)
	for i := range stamps {
		stamps[i] = telem.TimeStamp(i+1) * telem.SecondTS
	}
	w, err := fs.OpenWriter(b.Context(), svcframer.WriterConfig{
		Start:          stamps[0],
		Keys:           keys,
		ControlSubject: testSubject,
	})
	if err != nil {
		b.Fatal(err)
	}
	authorized, err := w.Write(frame.NewMulti(keys, []telem.Series{
		telem.NewSeries(stamps),
		telem.NewSeries(values),
	}))
	if err != nil || !authorized {
		b.Fatalf("write failed: %v", err)
	}
	if err = w.Close(); err != nil {
		b.Fatal(err)
	}
}

// BenchmarkExport encodes a read of 100,000 samples of one channel and its index.
func BenchmarkExport(b *testing.B) {
	for _, enc := range []struct {
		name    string
		encoder http.Encoder
	}{
		{"CSV", framer.NewCSVEncoder()},
		{"TDMS", framer.NewTDMSEncoder()},
	} {
		b.Run(enc.name, func(b *testing.B) {
			res, closeCore := openExport(b, 100_000)
			defer closeCore()
			b.ReportAllocs()
			for b.Loop() {
				if err := enc.encoder.
					EncodeStream(b.Context(), io.Discard, res); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
