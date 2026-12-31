// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package storage_test

import (
	"archive/tar"
	"context"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	cesiumtestutil "github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	"github.com/synnaxlabs/synnax/pkg/storage"
	. "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var (
	indexCh = cesiumtestutil.Channel{
		Key:      1,
		IsIndex:  true,
		DataType: telem.TimestampT,
	}
	dataCh  = cesiumtestutil.Channel{Key: 2, Index: 1, DataType: telem.Float64T}
	addedCh = cesiumtestutil.Channel{
		Key:      3,
		Index:    1,
		DataType: telem.Float64T,
	}
)

// beRefused matches an error that storage.ErrRefused marks.
func beRefused() types.GomegaMatcher {
	return MatchError(
		func(err error) bool { return errors.Is(err, storage.ErrRefused) },
		"storage.ErrRefused",
	)
}

// openLayer opens a Layer on dir as a Core of the given version, and commits the update
// that the open starts, as a Core does before it serves clients.
func openLayer(ctx context.Context, dir, version string) *storage.Layer {
	GinkgoHelper()
	l := MustSucceed(storage.OpenLayer(
		ctx,
		storage.LayerConfig{Dirname: dir, Version: version, LogFileSize: LogFileSize},
	))
	if l.Update != nil {
		Expect(l.Update.Commit()).To(Succeed())
	}
	return l
}

// samples returns the three samples that write and writeOld give key, from start
// seconds.
func samples(start int, key cesium.ChannelKey) telem.Series {
	if key == indexCh.Key {
		return telem.NewSeriesSecondsTSV(
			telem.TimeStamp(start),
			telem.TimeStamp(start+1),
			telem.TimeStamp(start+2),
		)
	}
	return telem.NewSeriesV(1.0, 2.0, 3.0)
}

// write writes three samples to each of the channels, starting at start seconds.
func write(
	ctx context.Context,
	l *storage.Layer,
	start int,
	keys ...cesium.ChannelKey,
) {
	GinkgoHelper()
	series := make(map[cesium.ChannelKey]telem.Series, len(keys))
	for _, key := range keys {
		series[key] = samples(start, key)
	}
	writeSeries(ctx, l, start, series)
}

// writeSeries writes the samples of each channel in series in one commit, starting at
// start seconds.
func writeSeries(
	ctx context.Context,
	l *storage.Layer,
	start int,
	series map[cesium.ChannelKey]telem.Series,
) {
	GinkgoHelper()
	types := make(map[cesium.ChannelKey]telem.DataType, len(series))
	for key, s := range series {
		types[key] = s.DataType
	}
	keys := slices.Sorted(maps.Keys(series))
	w := MustSucceed(l.TS.OpenWriter(ctx, cesium.WriterConfig{
		Channels: keys,
		Types:    types,
		Clock:    indexCh.Key,
		Start:    telem.TimeStamp(start) * telem.SecondTS,
	}))
	MustSucceed2(w.Write(ctx, telem.MultiFrame(
		keys,
		lo.Map(keys, func(key cesium.ChannelKey, _ int) telem.Series {
			return series[key]
		}),
	), nil))
	MustSucceed2(w.Commit(ctx, nil))
	Expect(w.Close(ctx)).To(Succeed())
}

// createOld makes dir hold the data of a Core of the given version that never opened
// the pointer log: a key-value store with no Cesium identity, and an empty Cesium
// directory for the files of the old layout.
func createOld(ctx context.Context, dir, version string) {
	GinkgoHelper()
	l := openLayer(ctx, dir, version)
	Expect(l.KV.Delete(ctx, []byte("cesium.identity"))).To(Succeed())
	Expect(l.Close(ctx)).To(Succeed())
	root := filepath.Join(dir, "cesium")
	Expect(os.RemoveAll(root)).To(Succeed())
	Expect(os.Mkdir(root, 0o700)).To(Succeed())
}

// writeOld writes three samples to each of the channels in the Cesium directory of
// dir, starting at start seconds, as a Core before 0.63 does: one more data file and
// pointer for each channel.
func writeOld(dir string, start int, keys ...cesium.ChannelKey) {
	GinkgoHelper()
	writeOldOn(
		MustSucceed(xfs.Default.Sub(filepath.Join(dir, "cesium"))),
		start,
		keys...,
	)
}

// writeOldOn does what writeOld does, in the Cesium directory fs.
func writeOldOn(fs xfs.FS, start int, keys ...cesium.ChannelKey) {
	GinkgoHelper()
	held := make(map[cesium.ChannelKey]oldlayout.Key)
	for _, k := range MustSucceed(oldlayout.Read(fs)) {
		held[k.Channel.Key] = k
	}
	written := make([]oldlayout.Key, len(keys))
	for i, key := range keys {
		k, ok := held[key]
		if !ok {
			ch := map[cesium.ChannelKey]cesiumtestutil.Channel{
				indexCh.Key: indexCh,
				dataCh.Key:  dataCh,
				addedCh.Key: addedCh,
			}[key]
			index := ch.Index
			if ch.IsIndex {
				index = ch.Key
			}
			k = oldlayout.Key{
				Channel: oldlayout.Channel{
					Key:      ch.Key,
					Index:    index,
					IsIndex:  ch.IsIndex,
					DataType: ch.DataType,
					Version:  3,
				},
				Files: map[uint16][]byte{},
			}
		}
		b := samples(start, key).Data
		k.Counter++
		file := uint16(k.Counter)
		k.Files[file] = b
		first := telem.TimeStamp(start) * telem.SecondTS
		k.Pointers = append(k.Pointers, oldlayout.Pointer{
			TimeRange: first.Range(first + 2*telem.SecondTS + 1),
			File:      file,
			Size:      uint32(len(b)),
		})
		written[i] = k
	}
	Expect(oldlayout.Write(fs, written...)).To(Succeed())
}

// oldSamples returns the bytes of indexCh and dataCh that a read returns after
// writeOld wrote both at each of starts.
func oldSamples(starts ...int) map[cesium.ChannelKey][]byte {
	data := make(map[cesium.ChannelKey][]byte)
	for _, start := range starts {
		for _, key := range []cesium.ChannelKey{indexCh.Key, dataCh.Key} {
			data[key] = append(data[key], samples(start, key).Data...)
		}
	}
	return data
}

func writeFile(path, data string) {
	GinkgoHelper()
	Expect(os.WriteFile(path, []byte(data), 0o600)).To(Succeed())
}

func newBackups(dir string) *storage.Backups {
	GinkgoHelper()
	return MustSucceed(storage.NewBackups(storage.BackupsConfig{Dirname: dir}))
}

// onlyBackup returns the name of the one backup of the data directory dir.
func onlyBackup(dir string) string {
	GinkgoHelper()
	backups := MustSucceed(newBackups(dir).List())
	Expect(backups).To(HaveLen(1))
	return backups[0].Name
}

func archiveFile(dir, name string) string {
	return filepath.Join(dir, "backups", name+".tar")
}

type archiveEntry struct {
	header *tar.Header
	data   []byte
}

func readArchive(file string) []archiveEntry {
	GinkgoHelper()
	f := MustSucceed(os.Open(filepath.Clean(file)))
	defer func() { Expect(f.Close()).To(Succeed()) }()
	r := tar.NewReader(f)
	var read []archiveEntry
	for {
		header, err := r.Next()
		if err == io.EOF {
			return read
		}
		Expect(err).ToNot(HaveOccurred())
		read = append(
			read,
			archiveEntry{header: header, data: MustSucceed(io.ReadAll(r))},
		)
	}
}

func archiveEntries(file string) []string {
	GinkgoHelper()
	entries := readArchive(file)
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.header.Name
	}
	return names
}

// dropFromArchive rewrites the archive file without the directory dir.
func dropFromArchive(file, dir string) {
	GinkgoHelper()
	read := readArchive(file)
	f := MustSucceed(os.Create(filepath.Clean(file)))
	w := tar.NewWriter(f)
	for _, e := range read {
		if strings.HasPrefix(e.header.Name, dir+"/") {
			continue
		}
		Expect(w.WriteHeader(e.header)).To(Succeed())
		MustSucceed(w.Write(e.data))
	}
	Expect(w.Close()).To(Succeed())
	Expect(f.Close()).To(Succeed())
}

var _ = Describe("Backup", func() {
	var dir string
	BeforeEach(func() { dir = newDataDir() })

	It(
		"Should copy the key-value store and the channel metadata",
		func(ctx SpecContext) {
			l := openLayer(ctx, dir, "0.59.0")
			Expect(l.KV.Set(ctx, []byte("key"), []byte("value"))).To(Succeed())
			Expect(l.Close(ctx)).To(Succeed())
			createOld(ctx, dir, "0.59.0")
			writeOld(dir, 1, indexCh.Key, dataCh.Key)
			openAt(ctx, dir, "0.60.0")

			archived := archiveEntries(archiveFile(dir, onlyBackup(dir)))
			Expect(archived).To(ContainElements(
				"kv/",
				"cesium/",
				"cesium/1/meta.json",
				"cesium/2/meta.json",
			))
			Expect(archived).To(ContainElement(MatchRegexp(`^kv/.+`)))
			Expect(archived).To(HaveEach(Or(
				Equal("cesium/"),
				HavePrefix("kv/"),
				HaveSuffix("/meta.json"),
			)))
		},
	)

	It(
		"Should keep the newest complete backups and remove unfinished ones",
		func(ctx SpecContext) {
			openAt(ctx, dir, "0.0.0")
			backups := filepath.Join(dir, "backups")
			Expect(
				os.MkdirAll(filepath.Join(backups, "orphaned-5"), 0o700),
			).To(Succeed())
			for _, name := range []string{
				"0000000001-0.57.0.tar",
				"0000000002-0.58.0.tar",
				"0000000003-0.59.0.tar",
				"0000000004-0.59.1.tar.partial",
			} {
				writeFile(filepath.Join(backups, name), "")
			}
			openAt(ctx, dir, "0.60.0")
			Expect(entries(backups)).To(ConsistOf(
				"0000000002-0.58.0.tar",
				"0000000003-0.59.0.tar",
				HaveSuffix("-before-0.61.0.tar"),
				"orphaned-5",
			))
		},
	)

	It(
		"Should remove unfinished backups before it backs up again",
		func(ctx SpecContext) {
			openAt(ctx, dir, "0.59.0")
			Expect(os.MkdirAll(filepath.Join(dir, "backups"), 0o700)).To(Succeed())
			writeFile(
				filepath.Join(dir, "backups", "0000000001-0.58.0.tar.partial"),
				"",
			)
			// A directory in place of a metadata file makes the copy fail.
			Expect(os.MkdirAll(filepath.Join(dir, "cesium", "9", "meta.json"), 0o700)).
				To(Succeed())
			Expect(storage.OpenLayer(
				ctx,
				storage.LayerConfig{
					Dirname:     dir,
					Version:     "0.60.0",
					LogFileSize: LogFileSize,
				},
			)).Error().To(MatchError(ContainSubstring("failed to back up metadata")))
			Expect(entries(filepath.Join(dir, "backups"))).
				To(ConsistOf(HaveSuffix("-0.59.0.tar.partial")))
		},
	)
})

var _ = Describe("Backups", func() {
	var dir string
	BeforeEach(func() { dir = newDataDir() })

	It("Should return an error for a missing data directory", func() {
		Expect(storage.NewBackups(storage.BackupsConfig{Dirname: dir})).Error().
			To(MatchError(fs.ErrNotExist))
	})

	It("Should require a data directory", func() {
		Expect(storage.NewBackups(storage.BackupsConfig{})).Error().
			To(MatchError(ContainSubstring("dirname: required")))
	})

	It("Should return nothing when there are no backups", func() {
		Expect(os.MkdirAll(dir, 0o700)).To(Succeed())
		Expect(MustSucceed(newBackups(dir).List())).To(BeEmpty())
	})

	It("Should list only complete backups, oldest first", func() {
		backups := filepath.Join(dir, "backups")
		for _, name := range []string{"orphaned-4", "0000000005-0.61.0.tar"} {
			Expect(os.MkdirAll(filepath.Join(backups, name), 0o700)).To(Succeed())
		}
		for _, name := range []string{
			"0000000002-0.60.0-rc.1.tar",
			"0000000001-unknown.tar",
			"0000000003-0.60.0.tar.partial",
			"0000000004-0.60.0",
			"0000000006-before-0.61.0.tar",
		} {
			writeFile(filepath.Join(backups, name), "")
		}
		Expect(MustSucceed(newBackups(dir).List())).To(Equal([]storage.Backup{
			{
				Name:    "0000000001-unknown",
				Time:    time.Unix(1, 0),
				Version: storage.UnknownVersion,
			},
			{
				Name:    "0000000002-0.60.0-rc.1",
				Time:    time.Unix(2, 0),
				Version: "0.60.0-rc.1",
			},
			{
				Name:    "0000000006-before-0.61.0",
				Time:    time.Unix(6, 0),
				Version: storage.UnknownVersion,
			},
		}))
	})
})
