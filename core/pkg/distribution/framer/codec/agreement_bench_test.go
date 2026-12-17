// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package codec_test

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/codec"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/x/telem"
)

// declaredShape returns a codec of n float32 keys whose series run on the given number
// of unrequested clocks, a frame of the data and the clocks, and a frame of the data.
func declaredShape(n, clocks int) (*codec.Codec, framer.Frame, framer.Frame) {
	var (
		keys      = make(channel.Keys, n)
		dataTypes = make([]telem.DataType, n)
		all       = make(channel.Keys, 0, n+clocks)
		series    = make([]telem.Series, 0, n+clocks)
	)
	for i := range keys {
		keys[i] = channel.Key(i + 1)
		dataTypes[i] = telem.Float32T
		s := telem.NewSeries(make([]float32, 1))
		s.Clock = uint32(n + 1 + i%clocks)
		all, series = append(all, keys[i]), append(series, s)
	}
	data := frame.NewMulti(keys, series)
	for i := range clocks {
		key := channel.Key(n + 1 + i)
		s := telem.NewSeriesV[telem.TimeStamp](1)
		s.Clock = uint32(key)
		all, series = append(all, key), append(series, s)
	}
	return codec.NewStatic(keys, dataTypes), frame.NewMulti(all, series), data
}

// BenchmarkEncodeDeclared encodes a frame of data on declared clocks that the frame
// does not hold, after a frame that declared them.
func BenchmarkEncodeDeclared(b *testing.B) {
	for _, sh := range [][2]int{{10, 1}, {1000, 10}, {10_000, 100}} {
		b.Run(fmt.Sprintf("keys=%d/clocks=%d", sh[0], sh[1]), func(b *testing.B) {
			cd, first, data := declaredShape(sh[0], sh[1])
			if _, err := cd.Encode(b.Context(), first); err != nil {
				b.Fatal(err)
			}
			w := bytes.NewBuffer(nil)
			b.ReportAllocs()
			for b.Loop() {
				if err := cd.EncodeStream(b.Context(), w, data); err != nil {
					b.Fatal(err)
				}
				w.Reset()
			}
		})
	}
}
