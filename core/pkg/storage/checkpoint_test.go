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
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing/iotest"

	"github.com/cockroachdb/pebble/v2/vfs"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/synnax/pkg/storage"
	. "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

// noRoomFS is a vfs.FS on a disk with no room for the copies of a checkpoint.
type noRoomFS struct{ vfs.FS }

func (f noRoomFS) Create(
	name string,
	category vfs.DiskWriteCategory,
) (vfs.File, error) {
	if strings.Contains(name, "checkpoints") {
		return nil, syscall.ENOSPC
	}
	return f.FS.Create(name, category)
}

// keepingFS is a vfs.FS that fails to remove a folder and its files.
type keepingFS struct{ vfs.FS }

func (keepingFS) RemoveAll(string) error { return syscall.EACCES }

// brokenWriter fails each write after the first size bytes.
type brokenWriter struct {
	size int
	err  error
}

func (w *brokenWriter) Write(p []byte) (int, error) {
	if w.size -= len(p); w.size < 0 {
		return 0, w.err
	}
	return len(p), nil
}

var _ = Describe("WriteBackup", func() {
	const version = "0.63.0"
	var dir string
	BeforeEach(func() { dir = newDataDir() })

	// value returns the value of key in l.
	value := func(l *storage.Layer, key string) string {
		GinkgoHelper()
		v, closer := MustSucceed2(l.KV.Get([]byte(key)))
		s := string(v)
		Expect(closer.Close()).To(Succeed())
		return s
	}

	// backUp writes a backup of l to a new file and returns its path.
	backUp := func(ctx context.Context, l *storage.Layer) string {
		GinkgoHelper()
		file := filepath.Join(GinkgoT().TempDir(), "backup.tar")
		f := MustSucceed(os.Create(filepath.Clean(file)))
		Expect(l.WriteBackup(ctx, f)).To(Succeed())
		Expect(f.Close()).To(Succeed())
		return file
	}

	// unpack returns a new data directory with the content of the archive file.
	unpack := func(file string) string {
		GinkgoHelper()
		to := newDataDir()
		for _, entry := range readArchive(file) {
			name := filepath.Join(to, filepath.FromSlash(entry.header.Name))
			if entry.header.FileInfo().IsDir() {
				Expect(os.MkdirAll(name, 0o700)).To(Succeed())
			} else {
				writeFile(name, string(entry.data))
			}
		}
		return to
	}

	// expectNoCheckpoint asserts that the data directory holds no checkpoint.
	expectNoCheckpoint := func() {
		GinkgoHelper()
		Expect(filepath.Glob(filepath.Join(dir, "kv", "synnax-kv.checkpoints", "*"))).
			To(BeEmpty())
	}

	It("Should open in an empty folder when taken during writes", func(
		ctx SpecContext,
	) {
		l := openLayer(ctx, dir, version)
		stopRun := StartRun(l.Run)
		write(ctx, l, 10, indexCh.Key, dataCh.Key)
		Expect(l.KV.Set(ctx, []byte("before"), []byte("stored"))).To(Succeed())
		writeCtx, stopWrites := context.WithCancel(ctx)
		defer stopWrites()
		writes := make(chan error, 1)
		// Not GoRun, which waits until the goroutine parks: on a fast disk, this one
		// never does.
		go func() {
			var err error
			for i := 0; err == nil && writeCtx.Err() == nil; i++ {
				key := fmt.Appendf(nil, "during-%d", i)
				err = l.KV.Set(writeCtx, key, bytes.Repeat(key, 1000))
			}
			writes <- err
		}()
		Eventually(func() error {
			_, closer, err := l.KV.Get([]byte("during-10"))
			if err != nil {
				return err
			}
			return closer.Close()
		}).Should(Succeed())
		file := backUp(ctx, l)
		stopWrites()
		Eventually(writes).Should(Receive(Succeed()))
		stopRun()
		Expect(l.Close(ctx)).To(Succeed())

		l = MustSucceed(storage.OpenLayer(ctx, storage.LayerConfig{
			Dirname:     unpack(file),
			Version:     version,
			LogFileSize: LogFileSize,
		}))
		Expect(l.Update).To(BeNil())
		Expect(value(l, "before")).To(Equal("stored"))
		Expect(value(l, "during-10")).To(Equal(strings.Repeat("during-10", 1000)))
		Expect(storedKeys(l)).To(BeEmpty())
		stopRun = StartRun(l.Run)
		write(ctx, l, 20, indexCh.Key, dataCh.Key)
		write(ctx, l, 5, indexCh.Key, dataCh.Key)
		stopRun()
		Expect(l.Close(ctx)).To(Succeed())
	})

	It("Should hold the store and the version, and leave nothing behind", func(
		ctx SpecContext,
	) {
		l := DeferCloseContext(openLayer(ctx, dir, version))
		for _, stored := range []string{"first", "second"} {
			Expect(l.KV.Set(ctx, []byte("key"), []byte(stored))).To(Succeed())
			entries := archiveEntries(backUp(ctx, l))
			Expect(entries[0]).To(Equal("kv/"))
			Expect(entries[1 : len(entries)-1]).To(HaveEach(HavePrefix("kv/")))
			Expect(entries[len(entries)-1]).To(Equal("VERSION"))
			expectNoCheckpoint()
		}
		Expect(newBackups(dir).List()).To(BeEmpty())
	})

	It("Should leave nothing behind while the store has a table open", func(
		ctx SpecContext,
	) {
		l := openLayer(ctx, dir, version)
		Expect(l.KV.Set(ctx, []byte("key"), []byte("value"))).To(Succeed())
		Expect(l.Close(ctx)).To(Succeed())
		// An open flushes the log of the last one to a table, and a read opens the
		// table.
		l = DeferCloseContext(openLayer(ctx, dir, version))
		Expect(value(l, "key")).To(Equal("value"))
		Expect(archiveEntries(backUp(ctx, l))).To(ContainElement(HaveSuffix(".sst")))
		expectNoCheckpoint()
	})

	It("Should hold the unknown version when no Core recorded one", func(
		ctx SpecContext,
	) {
		l := OpenLayer(ctx)
		DeferCleanup(l.Close)
		file := backUp(ctx, l.Layer)
		entries := readArchive(file)
		last := entries[len(entries)-1]
		Expect(last.header.Name).To(Equal("VERSION"))
		Expect(string(last.data)).To(Equal(storage.UnknownVersion))
		dir := unpack(file)
		openAt(ctx, dir, version)
		Expect(recordedVersion(dir)).To(Equal(version))
	})

	It("Should leave the store as it was when the disk has no room for the copy", func(
		ctx SpecContext,
	) {
		l := DeferCloseContext(MustSucceed(storage.OpenLayer(ctx, storage.LayerConfig{
			Dirname:     dir,
			Version:     version,
			KVFS:        noRoomFS{FS: vfs.Default},
			LogFileSize: LogFileSize,
		})))
		Expect(l.WriteBackup(ctx, io.Discard)).To(MatchError(syscall.ENOSPC))
		expectNoCheckpoint()
		Expect(l.KV.Set(ctx, []byte("key"), []byte("value"))).To(Succeed())
		Expect(value(l, "key")).To(Equal("value"))
	})

	It("Should return the error of the writer and leave nothing behind", func(
		ctx SpecContext,
	) {
		l := DeferCloseContext(openLayer(ctx, dir, version))
		broken := errors.New("broken")
		Expect(l.WriteBackup(ctx, &brokenWriter{size: 1024, err: broken})).
			To(MatchError(broken))
		expectNoCheckpoint()
	})

	It("Should finish when it cannot remove its files", func(ctx SpecContext) {
		l := MustSucceed(storage.OpenLayer(ctx, storage.LayerConfig{
			Dirname:     dir,
			Version:     version,
			KVFS:        keepingFS{FS: vfs.Default},
			LogFileSize: LogFileSize,
		}))
		Expect(archiveEntries(backUp(ctx, l))).To(ContainElement("VERSION"))
		Expect(filepath.Glob(filepath.Join(dir, "kv", "synnax-kv.checkpoints", "*"))).
			To(HaveLen(1))
		Expect(l.Close(ctx)).To(Succeed())
		DeferCloseContext(openLayer(ctx, dir, version))
		expectNoCheckpoint()
	})

	It("Should stop when the context ends", func(ctx SpecContext) {
		l := DeferCloseContext(openLayer(ctx, dir, version))
		ended, cancel := context.WithCancel(ctx)
		cancel()
		Expect(l.WriteBackup(ended, io.Discard)).To(MatchError(context.Canceled))
		expectNoCheckpoint()
	})

	It("Should remove at the open what a crash left", func(ctx SpecContext) {
		left := filepath.Join(dir, "kv", "synnax-kv.checkpoints", "left")
		Expect(os.MkdirAll(left, 0o700)).To(Succeed())
		writeFile(filepath.Join(left, "000001.log"), "log")
		DeferCloseContext(openLayer(ctx, dir, version))
		expectNoCheckpoint()
	})

	It("Should open when it cannot remove what a crash left", func(ctx SpecContext) {
		DeferCloseContext(MustSucceed(storage.OpenLayer(ctx, storage.LayerConfig{
			Dirname:     dir,
			Version:     version,
			KVFS:        keepingFS{FS: vfs.Default},
			LogFileSize: LogFileSize,
		})))
	})
})

// beInvalidBackup matches an error that storage.ErrInvalidBackup marks.
func beInvalidBackup() types.GomegaMatcher {
	return MatchError(
		func(err error) bool { return errors.Is(err, storage.ErrInvalidBackup) },
		"storage.ErrInvalidBackup",
	)
}

var _ = Describe("CheckBackup", func() {
	// archive returns a tar archive of entries. An entry with no type is a file.
	archive := func(entries ...archiveEntry) []byte {
		GinkgoHelper()
		var b bytes.Buffer
		w := tar.NewWriter(&b)
		for _, e := range entries {
			header := *e.header
			if header.Typeflag == 0 {
				header.Typeflag = tar.TypeReg
			}
			header.Mode = 0o600
			header.Size = int64(len(e.data))
			Expect(w.WriteHeader(&header)).To(Succeed())
			MustSucceed(w.Write(e.data))
		}
		Expect(w.Close()).To(Succeed())
		return b.Bytes()
	}
	file := func(name, data string) archiveEntry {
		return archiveEntry{header: &tar.Header{Name: name}, data: []byte(data)}
	}
	table := file("kv/000001.sst", strings.Repeat("a", 2000))
	version := file("VERSION", "0.63.0\n")

	DescribeTable("a backup that WriteBackup made", func(
		ctx SpecContext,
		opened, expected string,
	) {
		l := DeferCloseContext(openLayer(ctx, newDataDir(), opened))
		Expect(l.KV.Set(ctx, []byte("key"), []byte("value"))).To(Succeed())
		var b bytes.Buffer
		Expect(l.WriteBackup(ctx, &b)).To(Succeed())
		half := bytes.NewReader(b.Bytes()[:b.Len()/2])
		Expect(storage.CheckBackup(half)).Error().To(beInvalidBackup())
		Expect(storage.CheckBackup(&b)).To(Equal(expected))
	},
		Entry("of a release", "0.63.0", "0.63.0"),
		Entry("of a candidate", "0.63.0-rc.1", "0.63.0-rc.1"),
		Entry("of a dev Core", "0.0.0", storage.UnknownVersion),
	)

	It("Should refuse a backup that is cut off at any byte of its entries", func() {
		whole := archive(table, version)
		// The last byte of the version comes before its padding and the two empty
		// blocks that end an archive.
		entries := bytes.LastIndexByte(whole, '\n') + 1
		for end := range entries {
			Expect(storage.CheckBackup(bytes.NewReader(whole[:end]))).Error().
				To(beInvalidBackup(), "cut off at %d", end)
		}
		Expect(storage.CheckBackup(bytes.NewReader(whole[:entries]))).
			To(Equal("0.63.0"))
		Expect(storage.CheckBackup(bytes.NewReader(whole))).To(Equal("0.63.0"))
	})

	DescribeTable("a file that is not a whole backup", func(
		message string,
		entries ...archiveEntry,
	) {
		Expect(storage.CheckBackup(bytes.NewReader(archive(entries...)))).Error().
			To(SatisfyAll(
				beInvalidBackup(),
				MatchError(ContainSubstring(message)),
			))
	},
		Entry("with no entry", "no VERSION at the end"),
		Entry("with no version", "no VERSION at the end", table),
		Entry("with an entry after the version", "no VERSION at the end",
			version, table),
		Entry("with no store", "no files in kv", version),
		Entry("with an empty store", "no files in kv",
			archiveEntry{header: &tar.Header{Name: "kv/", Typeflag: tar.TypeDir}},
			version),
		Entry("with an invalid version", `invalid version "newest" in VERSION`,
			table, file("VERSION", "newest")),
		Entry("with an empty version", `invalid version "" in VERSION`,
			table, file("VERSION", "")),
		Entry("with a version that has no end", "in VERSION",
			table, file("VERSION", strings.Repeat("0", 1<<20))),
		Entry("with an entry above the folder",
			`archive entry "../escape" is not a local path`,
			table, file("../escape", ""), version),
		Entry("with an absolute path",
			`archive entry "/etc/escape" is not a local path`,
			table, file("/etc/escape", ""), version),
		Entry("with a path that leaves the store",
			`archive entry "kv/../secrets.key" is not a local path`,
			table, file("kv/../secrets.key", ""), version),
		Entry("with a link",
			`archive entry "kv/link" is not a directory or a file`,
			table,
			archiveEntry{header: &tar.Header{
				Name:     "kv/link",
				Typeflag: tar.TypeSymlink,
				Linkname: "/etc",
			}},
			version),
	)

	It("Should refuse a file that is not an archive", func() {
		Expect(storage.CheckBackup(strings.NewReader(strings.Repeat("text", 1000)))).
			Error().To(beInvalidBackup())
	})

	It("Should take a backup of a newer Core that holds more files", func() {
		Expect(storage.CheckBackup(bytes.NewReader(archive(
			table, file("settings.json", "{}"), file("VERSION", "9.0.0"),
		)))).To(Equal("9.0.0"))
	})

	DescribeTable("the error of the reader", func(broken error) {
		whole := archive(table, version)
		Expect(storage.CheckBackup(io.MultiReader(
			bytes.NewReader(whole[:1024]),
			iotest.ErrReader(broken),
		))).Error().To(SatisfyAll(
			MatchError(broken),
			Not(beInvalidBackup()),
		))
	},
		Entry("of a file that does not read", syscall.EIO),
		Entry("of a download that stops", io.ErrUnexpectedEOF),
	)
})
