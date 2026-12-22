// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package read_test

import (
	"bytes"
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/read"
	icdv0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/telem"
)

// benchSource returns a source of one message with a timestamp field at /ts and n
// float fields at /f0 to /f(n-1), and a document of it. A stamped source writes the
// floats to data channels of one index channel that /ts stamps. Else each float writes
// to a virtual channel of its own.
func benchSource(b *testing.B, n int, stamped bool) (*read.Source, []byte) {
	b.Helper()
	const index channel.Key = 1
	ts := jsonField(
		"ts", "/ts", icd.TimestampJSONField{TimeFormat: payload.TimeFormatUnixNs},
	)
	fields := append(make([]icd.JSONField, 0, n+1), ts)
	channels := map[channel.Key]icdv0.Channel{}
	bindings := make([]icd.ReadBinding, 0, n+1)
	if stamped {
		channels[index] = icdv0.Channel{
			Name: "ts", DataType: telem.TimestampT, Index: true, IndexKey: index,
		}
		bindings = append(bindings, bind(ts, index))
	}
	var doc strings.Builder
	doc.WriteString(`{"ts":1767323045123456789`)
	for i := range n {
		name := "f" + strconv.Itoa(i)
		f := jsonField(name, "/"+name, icd.FloatJSONField{})
		fields = append(fields, f)
		key := channel.Key(i + 2)
		ch := icdv0.Channel{
			Name: name, DataType: telem.Float64T, Virtual: !stamped,
		}
		if stamped {
			ch.IndexKey = index
		}
		channels[key] = ch
		bindings = append(bindings, bind(f, key))
		fmt.Fprintf(&doc, ",%q:1234.5678", name)
	}
	doc.WriteByte('}')
	m := jsonMessage("bench", fields...)
	rm := readOf(m, bindings...)
	if stamped {
		rm = timed(ts, rm)
	}
	ic := icd.ICD{Key: uuid.New(), Name: "bench", Messages: []icd.Message{m}}
	rd := readAt(0, ic.Key, rm)
	resolver := read.NewResolver(nil, func(
		context.Context,
		gorp.Snapshot,
		[]channel.Key,
	) (map[channel.Key]icdv0.Channel, error) {
		return channels, nil
	})
	c, err := resolver.NewChecker(
		b.Context(), nil, []read.Read{rd}, nil, map[icd.Key]icd.ICD{ic.Key: ic}, nil,
	)
	if err != nil {
		b.Fatal(err)
	}
	if err = c.Read(rd, nil); err != nil {
		b.Fatal(err)
	}
	s, err := c.Bind(rd)
	if err != nil {
		b.Fatal(err)
	}
	return s, []byte(doc.String())
}

// checkDecode checks that doc decodes to n samples of 1234.5678, each with the stamp
// of /ts when stamped.
func checkDecode(b *testing.B, s *read.Source, doc []byte, n int, stamped bool) {
	b.Helper()
	samples, ok, err := s.Decode(doc)
	if err != nil || !ok {
		b.Fatalf("decode: ok %t, err %v", ok, err)
	}
	want := telem.NewSeriesV(1234.5678).Data
	count := 0
	for _, sample := range samples {
		if stamped && sample.Stamp != 1767323045123456789 {
			b.Fatalf("decode: stamp is %d", sample.Stamp)
		}
		for _, data := range sample.Data {
			if !bytes.Equal(data, want) {
				b.Fatalf("decode: sample is %v, not %v", data, want)
			}
			count++
		}
	}
	if count != n {
		b.Fatalf("decode: %d samples, not %d", count, n)
	}
}

func BenchmarkSourceDecode(b *testing.B) {
	for _, stamped := range []bool{true, false} {
		for _, n := range []int{1, 10, 100} {
			layout := "virtual"
			if stamped {
				layout = "indexed"
			}
			b.Run(fmt.Sprintf("%s/fields=%d", layout, n), func(b *testing.B) {
				s, doc := benchSource(b, n, stamped)
				checkDecode(b, s, doc, n, stamped)
				b.ReportAllocs()
				b.SetBytes(int64(len(doc)))
				for b.Loop() {
					if _, ok, err := s.Decode(doc); err != nil || !ok {
						b.Fatalf("decode: ok %t, err %v", ok, err)
					}
				}
			})
		}
	}
}
