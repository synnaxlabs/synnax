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
	"encoding/binary"
	"os"
	"path"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// probeLimitFS fails each Exists past the limit, so an open that probes a file key for
// each value of a damaged counter fails at once in place of running on. An open of a
// whole counter probes each file key at most once.
type probeLimitFS struct {
	xfs.FS
	probes *atomic.Int64
	limit  int64
}

func (f probeLimitFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	f.FS = sub
	return f, nil
}

func (f probeLimitFS) Exists(name string) (bool, error) {
	if f.probes.Add(1) > f.limit {
		return false, errors.New("the open probed more files than the directory holds")
	}
	return f.FS.Exists(name)
}

var _ = Describe("File counter after a crash", func() {
	const key cesium.ChannelKey = 1
	dir := channelKeyToPath(key)
	// open opens a DB on fs whose data files hold one domain each, and returns a
	// function that stops and closes it.
	open := func(ctx SpecContext, fs xfs.FS) (*cesium.DB, func()) {
		GinkgoHelper()
		db := MustSucceed(cesium.Open(
			ctx,
			"",
			cesium.WithFS(
				probeLimitFS{FS: fs, probes: &atomic.Int64{}, limit: 1<<16 + 1<<10},
			),
			cesium.WithFileSizeCap(8*telem.Byte),
			cesium.WithInstrumentation(PanicLogger()),
		))
		stop := GoRun(ctx, db.Run)
		return db, func() {
			GinkgoHelper()
			Expect(stop()).To(Succeed())
			Expect(db.Close(ctx)).To(Succeed())
		}
	}
	write := func(ctx SpecContext, db *cesium.DB, s telem.TimeStamp) {
		GinkgoHelper()
		Expect(commitFrame(
			ctx,
			db,
			s*telem.SecondTS,
			telem.UnaryFrame(key, telem.NewSeriesSecondsTSV(s, s+1)),
		)).To(Succeed())
	}
	// read returns the bytes of every sample of the channel, in time order.
	read := func(ctx SpecContext, db *cesium.DB) []byte {
		GinkgoHelper()
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, key))
		var b []byte
		for _, s := range fr.Get(key).Series {
			b = append(b, s.Data...)
		}
		return b
	}
	seconds := func(ss ...telem.TimeStamp) []byte {
		return telem.NewSeriesSecondsTSV(ss...).Data
	}
	// dataFiles returns the bytes of each data file of the channel that holds any.
	dataFiles := func(fs xfs.FS) map[string]string {
		GinkgoHelper()
		files := make(map[string]string)
		for _, info := range MustSucceed(fs.List(dir)) {
			if !dataFile.MatchString(info.Name()) || info.Name() == "index.domain" ||
				info.Size() == 0 {
				continue
			}
			b := MustSucceed(xfs.ReadFile(fs, path.Join(dir, info.Name())))
			files[info.Name()] = string(b)
		}
		return files
	}

	DescribeTable("Should open, read each durable domain, and write no data file over "+
		"one that holds data, when the file counter",
		func(ctx SpecContext, counter []byte) {
			fs := xfs.NewMem()
			db, closeDB := open(ctx, fs)
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{Key: key, IsIndex: true, DataType: telem.TimestampT},
			)).To(Succeed())
			write(ctx, db, 10)
			write(ctx, db, 20)
			write(ctx, db, 30)
			closeDB()
			before := dataFiles(fs)
			Expect(len(before)).To(BeNumerically(">", 1))
			f := MustSucceed(fs.Open(
				path.Join(dir, "counter.domain"),
				os.O_RDWR|os.O_TRUNC,
			))
			MustSucceed(f.Write(counter))
			Expect(f.Close()).To(Succeed())

			db, closeDB = open(ctx, fs)
			Expect(read(ctx, db)).To(Equal(seconds(10, 11, 20, 21, 30, 31)))
			write(ctx, db, 40)
			closeDB()
			after := dataFiles(fs)
			for name, data := range before {
				Expect(after).To(
					HaveKeyWithValue(name, data),
					"data file %s changed after the open",
					name,
				)
			}
			Expect(len(after)).To(BeNumerically(">", len(before)))

			db, closeDB = open(ctx, fs)
			Expect(read(ctx, db)).To(Equal(seconds(10, 11, 20, 21, 30, 31, 40, 41)))
			closeDB()
		},
		Entry("holds one byte", []byte{9}),
		Entry("holds three bytes", []byte{9, 0, 0}),
		Entry("holds zeros", []byte{0, 0, 0, 0}),
		Entry(
			"names a file key below a data file that survived",
			binary.LittleEndian.AppendUint32(nil, 1),
		),
		Entry(
			"names a value past the largest file key",
			binary.LittleEndian.AppendUint32(nil, 1<<16+1),
		),
		Entry(
			"holds a value that a damaged read could give",
			binary.LittleEndian.AppendUint32(nil, 1<<30),
		),
	)
})
