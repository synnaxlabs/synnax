// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/storage"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

const (
	// IndexKey is the key of the index channel that WriteSynced writes.
	IndexKey cesium.ChannelKey = 12
	// DataKey is the key of the data channel that WriteSyncedData writes.
	DataKey cesium.ChannelKey = 13
)

// frameMagic is the first four bytes of each frame of a log of the time-series storage.
var frameMagic = []byte("CPLF")

// PointerLog returns the config of the data directory dir on the pointer log layout.
func PointerLog(dir string) storage.LayerConfig {
	return storage.LayerConfig{Dirname: dir, Version: "0.0.0"}
}

// WriteSynced writes one commit of stamps at each of seconds to channel IndexKey of the
// data directory dir on the pointer log layout, each synced into its own frame of the
// storage log.
func WriteSynced(ctx context.Context, dir string, seconds ...[]telem.TimeStamp) {
	GinkgoHelper()
	writeSynced(ctx, dir, []cesium.ChannelKey{IndexKey}, seconds)
}

// WriteSyncedData writes as WriteSynced does, and writes the same stamps as the samples
// of channel DataKey, which channel IndexKey times.
func WriteSyncedData(ctx context.Context, dir string, seconds ...[]telem.TimeStamp) {
	GinkgoHelper()
	writeSynced(ctx, dir, []cesium.ChannelKey{IndexKey, DataKey}, seconds)
}

func writeSynced(
	ctx context.Context,
	dir string,
	keys []cesium.ChannelKey,
	seconds [][]telem.TimeStamp,
) {
	GinkgoHelper()
	l := MustSucceed(storage.OpenLayer(ctx, PointerLog(dir)))
	stop := GoRun(ctx, l.Run)
	for _, key := range keys {
		Expect(l.TS.CreateChannel(ctx, cesium.Channel{
			Key:      key,
			Index:    IndexKey,
			IsIndex:  key == IndexKey,
			DataType: telem.TimestampT,
		})).To(Succeed())
	}
	w := MustSucceed(l.TS.OpenWriter(ctx, cesium.WriterConfig{
		Channels: keys,
		Clock:    IndexKey,
		Start:    seconds[0][0] * telem.SecondTS,
	}))
	for _, s := range seconds {
		series := slices.Repeat(
			[]telem.Series{telem.NewSeriesSecondsTSV(s...)},
			len(keys),
		)
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, series), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Sync(ctx)).To(Succeed())
	}
	Expect(w.Close(ctx)).To(Succeed())
	Expect(stop()).To(Succeed())
	Expect(l.Close(ctx)).To(Succeed())
}

// BreakCommit flips a byte of the header of the frame of the first storage log of dir
// that holds the commit whose first stamp is first, as the first eight bytes in the log
// that hold first.
func BreakCommit(dir string, first telem.TimeStamp) {
	GinkgoHelper()
	f := MustSucceed(xfs.Default.Open(
		filepath.Join(dir, "cesium", "0000000000000001.log"),
		os.O_RDWR,
	))
	defer func() { Expect(f.Close()).To(Succeed()) }()
	b := make([]byte, MustSucceed(f.Stat()).Size())
	MustSucceed(f.ReadAt(b, 0))
	at := bytes.Index(b, binary.LittleEndian.AppendUint64(nil, uint64(first)))
	Expect(at).ToNot(Equal(-1))
	frame := bytes.LastIndex(b[:at], frameMagic)
	Expect(frame).ToNot(Equal(-1))
	MustSucceed(f.WriteAt([]byte{b[frame+8] ^ 0xFF}, int64(frame+8)))
	Expect(f.Sync()).To(Succeed())
}

// Stamps opens the data directory dir on the pointer log layout and returns the stamps
// of channel IndexKey.
func Stamps(ctx context.Context, dir string) []telem.TimeStamp {
	GinkgoHelper()
	l := MustSucceed(storage.OpenLayer(ctx, PointerLog(dir)))
	stop := GoRun(ctx, l.Run)
	fr := MustSucceed(l.TS.Read(ctx, telem.TimeRangeMax, IndexKey))
	Expect(stop()).To(Succeed())
	Expect(l.Close(ctx)).To(Succeed())
	var out []telem.TimeStamp
	for _, s := range fr.Get(IndexKey).Series {
		for i := range int(s.Len()) {
			out = append(out, telem.TimeStamp(MustSucceed(telem.ValueAs[int64](s, i))))
		}
	}
	return out
}
