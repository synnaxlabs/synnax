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
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/storage"
	. "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var matchNoRoom = SatisfyAll(
	MatchError(validate.ErrValidation),
	MatchError(MatchRegexp(
		`the disk has too little free space\. .*, which has [\d.]+ \w+ free$`,
	)),
)

var _ = Describe("Copy", func() {
	var from, to string
	BeforeEach(func() {
		from, to = GinkgoT().TempDir(), GinkgoT().TempDir()
	})
	// write writes a file of the data that last changed age ago.
	write := func(name, content string, age time.Duration) {
		GinkgoHelper()
		path := filepath.Join(from, name)
		Expect(os.MkdirAll(filepath.Dir(path), 0o700)).To(Succeed())
		Expect(os.WriteFile(path, []byte(content), 0o600)).To(Succeed())
		changed := time.Now().Add(-age)
		Expect(os.Chtimes(path, changed, changed)).To(Succeed())
	}
	open := func(cfgs ...storage.CopyConfig) *storage.Copy {
		GinkgoHelper()
		cfg := storage.CopyConfig{From: from, To: to, DiskReserve: new(telem.Size)}
		return MustOpen(storage.OpenCopy(append(
			[]storage.CopyConfig{cfg},
			cfgs...,
		)...))
	}
	// held returns the content of each file in the copy, and an empty text for each
	// directory, by their slash paths.
	held := func() map[string]string {
		GinkgoHelper()
		found := make(map[string]string)
		Expect(fs.WalkDir(os.DirFS(to), ".", func(
			name string,
			entry fs.DirEntry,
			err error,
		) error {
			if err != nil || name == "." {
				return err
			}
			found[name] = ""
			if !entry.IsDir() {
				found[name] = string(MustSucceed(fs.ReadFile(os.DirFS(to), name)))
			}
			return nil
		})).To(Succeed())
		return found
	}

	Describe("OpenCopy", func() {
		It("Should refuse a disk with too little free space", func() {
			write("a", "content", time.Hour)
			Expect(storage.OpenCopy(storage.CopyConfig{
				From:        from,
				To:          to,
				DiskReserve: new(telem.Size(1 << 60)),
			})).Error().To(matchNoRoom)
		})
		It("Should refuse data that holds a link", func() {
			write("a", "content", time.Hour)
			if err := os.Symlink(
				filepath.Join(from, "a"),
				filepath.Join(from, "b"),
			); err != nil {
				Skip("this user cannot make a link: " + err.Error())
			}
			Expect(storage.OpenCopy(storage.CopyConfig{From: from, To: to})).Error().
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(
						filepath.Join(from, "b")+" is a link or a special file, "+
							"which a copy of the data cannot hold",
					),
				))
		})
		DescribeTable("Should refuse a folder that does not exist", func(
			cfg func(missing string) storage.CopyConfig,
		) {
			missing := filepath.Join(to, "missing")
			Expect(storage.OpenCopy(cfg(missing))).Error().
				To(MatchError(fs.ErrNotExist))
		},
			Entry("as the data", func(missing string) storage.CopyConfig {
				return storage.CopyConfig{From: missing, To: to}
			}),
			Entry("as the copy", func(missing string) storage.CopyConfig {
				return storage.CopyConfig{From: from, To: missing}
			}),
		)
		DescribeTable("Should refuse a configuration with a part missing", func(
			cfg storage.CopyConfig,
			field string,
		) {
			Expect(storage.OpenCopy(cfg)).Error().
				To(MatchError(ContainSubstring(field)))
		},
			Entry("no data", storage.CopyConfig{To: "to"}, "from"),
			Entry("no copy", storage.CopyConfig{From: "from"}, "to"),
		)
	})

	Describe("Update", func() {
		It("Should copy each file and directory except for the lock files", func(
			ctx SpecContext,
		) {
			write("version", "0.63.0", time.Hour)
			write("cesium/1/0.domain", "telemetry", time.Hour)
			write("LOCK", "", time.Hour)
			write("kv/LOCK", "", time.Hour)
			write("kv/empty", "", time.Hour)
			Expect(os.Mkdir(filepath.Join(from, "backups"), 0o700)).To(Succeed())
			Expect(open().Update(ctx)).To(Equal(telem.Size(15)))
			Expect(held()).To(Equal(map[string]string{
				"version":           "0.63.0",
				"cesium":            "",
				"cesium/1":          "",
				"cesium/1/0.domain": "telemetry",
				"kv":                "",
				"kv/empty":          "",
				"backups":           "",
			}))
		})
		It("Should copy only what changed since the last one", func(ctx SpecContext) {
			write("same", "same", time.Hour)
			write("longer", "short", time.Hour)
			write("rewritten", "old", time.Hour)
			c := open()
			Expect(c.Update(ctx)).To(Equal(telem.Size(12)))
			Expect(c.Update(ctx)).To(BeZero())
			write("longer", "short and more", time.Hour)
			write("rewritten", "new", time.Minute)
			write("dir/added", "added", time.Hour)
			Expect(c.Update(ctx)).To(Equal(telem.Size(22)))
			Expect(held()).To(Equal(map[string]string{
				"same":      "same",
				"longer":    "short and more",
				"rewritten": "new",
				"dir":       "",
				"dir/added": "added",
			}))
		})
		It("Should write only the parts of a file that changed", func(
			ctx SpecContext,
		) {
			const part = 1 << 20
			content := strings.Repeat("a", part) + strings.Repeat("b", part) +
				strings.Repeat("c", part) + "end"
			write("a", content, time.Hour)
			c := open()
			Expect(c.Update(ctx)).To(Equal(telem.Size(3*part + 3)))
			By("Changing one byte in the middle, and adding to the end")
			content = content[:part] + "B" + content[part+1:] + " and more"
			write("a", content, time.Minute)
			Expect(c.Update(ctx)).To(Equal(telem.Size(part + 12)))
			Expect(held()).To(Equal(map[string]string{"a": content}))
			By("Changing only the time")
			write("a", content, time.Second)
			Expect(c.Update(ctx)).To(BeZero())
			By("Cutting it, and writing other bytes after the cut")
			content = content[:part+1]
			write("a", content, time.Minute)
			Expect(c.Update(ctx)).To(Equal(telem.Size(1)))
			Expect(held()).To(Equal(map[string]string{"a": content}))
			content += strings.Repeat("d", part)
			write("a", content, time.Hour)
			Expect(c.Update(ctx)).To(Equal(telem.Size(part + 1)))
			Expect(held()).To(Equal(map[string]string{"a": content}))
		})
		It("Should copy a file again that changed just before the last copy", func(
			ctx SpecContext,
		) {
			write("a", "old", time.Second)
			changed := MustSucceed(os.Stat(filepath.Join(from, "a"))).ModTime()
			c := open()
			Expect(c.Update(ctx)).To(Equal(telem.Size(3)))
			// On a disk with coarse times, this change keeps the time.
			write("a", "new", 0)
			Expect(os.Chtimes(filepath.Join(from, "a"), changed, changed)).
				To(Succeed())
			Expect(c.Update(ctx)).To(Equal(telem.Size(3)))
			Expect(held()).To(Equal(map[string]string{"a": "new"}))
		})
		It("Should remove what the Core removed", func(ctx SpecContext) {
			write("file", "file", time.Hour)
			write("dir/file", "file", time.Hour)
			write("dir/sub/file", "file", time.Hour)
			write("becomes_dir", "file", time.Hour)
			write("becomes_file/file", "file", time.Hour)
			c := open()
			Expect(c.Update(ctx)).To(Equal(telem.Size(20)))
			for _, name := range []string{"file", "dir", "becomes_dir", "becomes_file"} {
				Expect(os.RemoveAll(filepath.Join(from, name))).To(Succeed())
			}
			write("becomes_dir/file", "file", time.Hour)
			write("becomes_file", "file", time.Hour)
			Expect(c.Update(ctx)).To(Equal(telem.Size(8)))
			Expect(held()).To(Equal(map[string]string{
				"becomes_dir":      "",
				"becomes_dir/file": "file",
				"becomes_file":     "file",
			}))
		})
		It("Should let the Core rename and remove a file that it reads", func(
			ctx SpecContext,
		) {
			write("renamed", string(make([]byte, 3<<20)), time.Hour)
			write("removed", string(make([]byte, 3<<20)), time.Hour)
			var once sync.Once
			c := open(storage.CopyConfig{OnProgress: func(copied, _ telem.Size) {
				if copied == 0 {
					return
				}
				once.Do(func() {
					defer GinkgoRecover()
					Expect(os.Rename(
						filepath.Join(from, "renamed"),
						filepath.Join(from, "new_name"),
					)).To(Succeed())
					Expect(os.Remove(filepath.Join(from, "removed"))).To(Succeed())
				})
			}})
			Expect(c.Update(ctx)).To(BeNumerically(">", 0))
			Expect(c.Update(ctx)).To(Equal(telem.Size(3 << 20)))
			Expect(held()).To(And(HaveLen(1), HaveKey("new_name")))
		})
		It("Should report how much it copied, one count after the other", func(
			ctx SpecContext,
		) {
			const files = 200
			for i := range files {
				write(strconv.Itoa(i), "content", time.Hour)
			}
			write("large", string(make([]byte, 3<<20)), time.Hour)
			const total = telem.Size(3<<20 + files*len("content"))
			var counts, totals []telem.Size
			c := open(storage.CopyConfig{OnProgress: func(copied, all telem.Size) {
				counts, totals = append(counts, copied), append(totals, all)
			}})
			Expect(c.Update(ctx)).To(Equal(total))
			Expect(counts).To(HaveLen(1 + files + 3))
			Expect(slices.IsSorted(counts)).To(BeTrue())
			Expect(counts[0]).To(BeZero())
			Expect(counts[len(counts)-1]).To(Equal(total))
			Expect(totals).To(HaveEach(total))
		})
		It("Should stop before it takes the free space to keep", func(
			ctx SpecContext,
		) {
			write("a", string(make([]byte, 3<<20)), time.Hour)
			// A larger reserve is to the copy what a disk that fills is.
			reserve := telem.Size(0)
			c := open(storage.CopyConfig{
				DiskReserve: &reserve,
				OnProgress: func(copied, _ telem.Size) {
					if copied > 0 {
						reserve = 1 << 60
					}
				},
			})
			Expect(c.Update(ctx)).Error().To(matchNoRoom)
			Expect(MustSucceed(os.Stat(filepath.Join(to, "a"))).Size()).
				To(BeEquivalentTo(1 << 20))
		})
		It("Should stop when its context ends, and go on with the next call", func(
			ctx SpecContext,
		) {
			write("a", string(make([]byte, 5<<20)), time.Hour)
			canceled, cancel := context.WithCancel(ctx)
			c := open(storage.CopyConfig{OnProgress: func(copied, _ telem.Size) {
				if copied > 0 {
					cancel()
				}
			}})
			Expect(c.Update(canceled)).Error().To(MatchError(context.Canceled))
			Expect(c.Update(ctx)).To(Equal(telem.Size(5 << 20)))
			Expect(held()).To(HaveKeyWithValue("a", HaveLen(5<<20)))
		})
	})

	Describe("Finish", func() {
		It("Should fail while a Core works on the data", func(ctx SpecContext) {
			holdData(from)
			Expect(open().Finish(ctx)).Error().
				To(MatchError(locked, "storage.ErrLocked"))
		})
		It("Should complete the copy and keep each Core off the data", func(
			ctx SpecContext,
		) {
			WriteSynced(ctx, from, []telem.TimeStamp{1})
			c := open()
			Expect(c.Update(ctx)).To(BeNumerically(">", 0))
			WriteSynced(ctx, from, []telem.TimeStamp{2})
			lock := MustSucceed(c.Finish(ctx))
			cfg := storage.LayerConfig{
				Dirname:     from,
				Version:     "0.60.0",
				LogFileSize: LogFileSize,
			}
			Expect(storage.OpenLayer(ctx, cfg)).Error().
				To(MatchError(ContainSubstring("Failed to acquire lock")))
			both := []telem.TimeStamp{telem.SecondTS, 2 * telem.SecondTS}
			Expect(Stamps(ctx, to)).To(Equal(both))
			Expect(lock.Close()).To(Succeed())
			Expect(Stamps(ctx, from)).To(Equal(both))
		})
		It("Should hold all that a Core wrote while the copy went on", func(
			ctx SpecContext,
		) {
			const (
				// batchSize is the count of the samples in a commit.
				batchSize = 4096
				updates   = 20
			)
			l := MustSucceed(storage.OpenLayer(ctx, PointerLog(from)))
			stopCore := GoRun(ctx, l.Run)
			w := MustSucceed(l.TS.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{IndexKey},
				Types: map[cesium.ChannelKey]telem.DataType{
					IndexKey: telem.TimestampT,
				},
				Clock: IndexKey,
				Start: 1,
			}))
			// write commits samples, then stores the number of the batch as a key.
			write := func(batch int) error {
				stamps := make([]telem.TimeStamp, batchSize)
				for i := range stamps {
					stamps[i] = telem.TimeStamp(batch*batchSize + i + 1)
				}
				if _, _, err := w.Write(ctx, telem.MultiFrame(
					[]cesium.ChannelKey{IndexKey},
					[]telem.Series{telem.NewSeries(stamps)},
				), nil); err != nil {
					return err
				}
				if _, _, err := w.Commit(ctx, nil); err != nil {
					return err
				}
				return l.KV.Set(ctx, []byte(strconv.Itoa(batch)), []byte("stored"))
			}
			var (
				batches atomic.Int64
				writes  = make(chan error, 1)
				enough  = make(chan struct{})
			)
			go func() {
				for ; ; batches.Add(1) {
					select {
					case <-enough:
						writes <- nil
						return
					default:
					}
					if err := write(int(batches.Load())); err != nil {
						writes <- err
						return
					}
				}
			}()
			c := open()
			for range updates {
				// The last update can hold all of the batch that goes on now.
				next := batches.Load() + 2
				Eventually(ctx, func() (int64, error) {
					select {
					case err := <-writes:
						return 0, StopTrying("the writer failed").Wrap(err)
					default:
						return batches.Load(), nil
					}
				}).Should(BeNumerically(">=", next))
				Expect(c.Update(ctx)).To(BeNumerically(">", 0))
			}
			close(enough)
			Eventually(writes).Should(Receive(BeNil()))
			Expect(w.Close(ctx)).To(Succeed())
			Expect(stopCore()).To(Succeed())
			Expect(l.Close(ctx)).To(Succeed())
			Expect(MustSucceed(c.Finish(ctx)).Close()).To(Succeed())

			stamps := Stamps(ctx, to)
			Expect(stamps).To(HaveLen(int(batches.Load()) * batchSize))
			Expect(slices.IsSorted(stamps)).To(BeTrue())
			Expect(stamps[0]).To(Equal(telem.TimeStamp(1)))
			Expect(stamps[len(stamps)-1]).To(Equal(telem.TimeStamp(len(stamps))))
			l = MustOpenContext(storage.OpenLayer(ctx, PointerLog(to)))
			for batch := range int(batches.Load()) {
				value, closer := MustSucceed2(l.KV.Get([]byte(strconv.Itoa(batch))))
				Expect(value).To(BeEquivalentTo("stored"))
				Expect(closer.Close()).To(Succeed())
			}
		}, SpecTimeout(time.Minute))
	})
})
