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
	"encoding/json/jsontext"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing/iotest"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Stream", func() {
	var from, to string
	BeforeEach(func() {
		from, to = GinkgoT().TempDir(), GinkgoT().TempDir()
		for name, content := range map[string]string{
			"LOCK":                    "",
			"kv/LOCK":                 "",
			"kv/000001.log":           "names",
			"cesium/1/0.domain":       "samples",
			"cesium/1/counter.domain": "",
		} {
			path := filepath.Join(from, name)
			Expect(os.MkdirAll(filepath.Dir(path), 0o700)).To(Succeed())
			Expect(os.WriteFile(path, []byte(content), 0o600)).To(Succeed())
		}
		Expect(os.Mkdir(filepath.Join(from, "cesium", "2"), 0o700)).To(Succeed())
	})
	extent := storage.Extent{Files: 3, Size: 12}
	link := func() {
		GinkgoHelper()
		if err := os.Symlink(from, filepath.Join(from, "link")); err != nil {
			Skip("this user cannot make a link: " + err.Error())
		}
	}
	matchLink := SatisfyAll(
		MatchError(validate.ErrValidation),
		MatchError(ContainSubstring("link is a link or a special file")),
	)
	send := func(ctx context.Context, note jsontext.Value) []byte {
		GinkgoHelper()
		var out bytes.Buffer
		source := MustOpen(storage.OpenSource(from))
		Expect(source.Send(ctx, &out, note)).To(Succeed())
		return out.Bytes()
	}
	// read returns the content of a file in the folder to.
	read := func(name string) string {
		GinkgoHelper()
		return string(MustSucceed(fs.ReadFile(os.DirFS(to), name)))
	}
	// extract writes the data in stream to the folder to.
	extract := func(ctx context.Context, stream io.Reader) error {
		opened, err := storage.OpenStream(stream)
		if err != nil {
			return err
		}
		return opened.Extract(
			ctx,
			storage.ExtractConfig{To: to, DiskReserve: new(telem.Size)},
		)
	}

	Describe("Measure", func() {
		It("Should count the files without the locks", func() {
			holdData(filepath.Join(from, "kv"))
			Expect(storage.Measure(from)).To(Equal(extent))
		})
		It("Should refuse data that holds a link", func() {
			link()
			Expect(storage.Measure(from)).Error().To(matchLink)
		})
		It("Should fail for a folder that does not exist", func() {
			Expect(storage.Measure(filepath.Join(from, "none"))).Error().
				To(MatchError(os.ErrNotExist))
		})
	})

	Describe("OpenSource", func() {
		It("Should keep a Core away from the data until it closes", func() {
			source := MustSucceed(storage.OpenSource(from))
			Expect(source.Extent()).To(Equal(extent))
			Expect(storage.OpenSource(from)).Error().
				To(MatchError(ContainSubstring("Failed to acquire lock")))
			Expect(source.Close()).To(Succeed())
			MustOpen(storage.OpenSource(from))
		})
		It("Should make no lock file that the data did not have", func() {
			Expect(os.Remove(filepath.Join(from, "LOCK"))).To(Succeed())
			MustOpen(storage.OpenSource(from))
			Expect(filepath.Join(from, "LOCK")).ToNot(BeAnExistingFile())
		})
		DescribeTable("Should return ErrLocked while a Core works on the data",
			func(dir string) {
				holdData(filepath.Join(from, dir))
				Expect(storage.OpenSource(from)).Error().
					To(MatchError(locked, "storage.ErrLocked"))
			},
			Entry("which locks its key-value store", "kv"),
			Entry("which also locks the folder", "."),
		)
		It("Should refuse data that holds a link", func() {
			link()
			Expect(storage.OpenSource(from)).Error().To(matchLink)
		})
		It("Should fail for a folder without a key-value store", func() {
			Expect(storage.OpenSource(to)).Error().To(MatchError(os.ErrNotExist))
		})
	})

	Describe("Send", func() {
		It("Should stop when its context ends", func(ctx SpecContext) {
			ctx2, cancel := context.WithCancel(ctx)
			cancel()
			source := MustOpen(storage.OpenSource(from))
			Expect(source.Send(ctx2, io.Discard, nil)).
				To(MatchError(context.Canceled))
		})
		It("Should fail when the data changed", func(ctx SpecContext) {
			source := MustOpen(storage.OpenSource(from))
			Expect(os.Remove(filepath.Join(from, "kv", "000001.log"))).To(Succeed())
			Expect(source.Send(ctx, io.Discard, nil)).To(MatchError(os.ErrNotExist))
		})
	})

	Describe("OpenStream", func() {
		It("Should read what the sender announced", func(ctx SpecContext) {
			stream := MustSucceed(storage.OpenStream(
				bytes.NewReader(send(ctx, jsontext.Value(`{"listen":":9090"}`))),
			))
			Expect(stream.Extent()).To(Equal(extent))
			Expect(stream.Note()).To(MatchJSON(`{"listen":":9090"}`))
		})
		It("Should read a stream without a note", func(ctx SpecContext) {
			stream := MustSucceed(storage.OpenStream(bytes.NewReader(send(ctx, nil))))
			Expect(stream.Extent()).To(Equal(extent))
			Expect(stream.Note()).To(BeEmpty())
		})
		It("Should fail for a stream that ends at once", func() {
			Expect(storage.OpenStream(&bytes.Buffer{})).Error().
				To(MatchError(io.ErrUnexpectedEOF))
		})
		DescribeTable(
			"Should refuse a first entry",
			func(name, content, text string) {
				Expect(storage.OpenStream(archive(file(name, content)))).Error().
					To(MatchError(ContainSubstring(text)))
			},
			Entry("with another name", "other.json", "{}", "the first entry is wrong"),
			Entry("that is too large", "data.json",
				string(make([]byte, 4_000_001)), "the first entry is wrong"),
			Entry(
				"that is not JSON",
				"data.json",
				"{",
				"failed to read the first entry",
			),
		)
	})

	Describe("Extract", func() {
		It("Should write the data and report how much", func(ctx SpecContext) {
			stream := MustSucceed(storage.OpenStream(bytes.NewReader(send(ctx, nil))))
			var written []telem.Size
			Expect(stream.Extract(ctx, storage.ExtractConfig{
				To:          to,
				DiskReserve: new(telem.Size),
				OnProgress: func(n, total telem.Size) {
					Expect(total).To(Equal(extent.Size))
					written = append(written, n)
				},
			})).To(Succeed())
			Expect(written).To(HaveExactElements(
				telem.Size(0), telem.Size(7), telem.Size(12),
			))
			Expect(storage.Measure(to)).To(Equal(extent))
			for name, content := range map[string]string{
				"kv/000001.log":           "names",
				"cesium/1/0.domain":       "samples",
				"cesium/1/counter.domain": "",
			} {
				Expect(read(name)).To(Equal(content))
			}
			Expect(filepath.Join(to, "cesium", "2")).To(BeADirectory())
			Expect(filepath.Join(to, "kv", "LOCK")).ToNot(BeAnExistingFile())
		})
		It("Should write a file of several parts", func(ctx SpecContext) {
			large := bytes.Repeat([]byte("0123456789"), 250_000)
			Expect(os.WriteFile(
				filepath.Join(from, "cesium", "1", "0.domain"), large, 0o600,
			)).To(Succeed())
			Expect(extract(ctx, bytes.NewReader(send(ctx, nil)))).To(Succeed())
			Expect(read("cesium/1/0.domain")).To(Equal(string(large)))
		})
		It("Should refuse a stream that ends early", func(ctx SpecContext) {
			sent := send(ctx, nil)
			// The last cut takes away only the end of the archive.
			for cut := 512; cut < len(sent); cut += 512 {
				to = GinkgoT().TempDir()
				Expect(extract(ctx, bytes.NewReader(sent[:cut]))).
					To(MatchError(io.ErrUnexpectedEOF), "%d of %d bytes", cut, len(sent))
			}
		})
		It("Should return the error of the reader", func(ctx SpecContext) {
			sent := send(ctx, nil)
			Expect(extract(ctx, io.MultiReader(
				bytes.NewReader(sent[:len(sent)-1500]),
				iotest.ErrReader(os.ErrDeadlineExceeded),
			))).To(MatchError(os.ErrDeadlineExceeded))
		})
		DescribeTable("Should refuse content that the sender did not announce",
			func(ctx SpecContext, files, size int, text string) {
				Expect(extract(ctx, archive(
					file(
						"data.json",
						fmt.Sprintf(`{"files":%d,"size":%d}`, files, size),
					),
					file("a", "12345"),
					file("b", "12345"),
				))).To(SatisfyAll(
					MatchError(storage.ErrIncomplete),
					MatchError(ContainSubstring(text)),
				))
			},
			Entry("too few files", 3, 10, "2 of 3 files came"),
			Entry("too little", 2, 11, "with 10 B of 11 B"),
			Entry("too many files", 1, 10, "more came"),
			Entry("too much", 2, 9, "more came"),
			Entry("a negative size", 2, -1, "more came"),
		)
		DescribeTable("Should refuse the entry",
			func(ctx SpecContext, entry tar.Header, text string) {
				outside := filepath.Join(filepath.Dir(to), "outside")
				Expect(extract(ctx, archive(
					file("data.json", `{"files":9,"size":0}`),
					tarEntry{Header: entry},
				))).To(MatchError(ContainSubstring(text)))
				Expect(outside).ToNot(BeAnExistingFile())
				Expect(os.ReadDir(to)).To(BeEmpty())
			},
			Entry("outside the folder",
				tar.Header{Typeflag: tar.TypeReg, Name: "../outside"},
				`archive entry "../outside" is not a local path`),
			Entry("with an absolute path",
				tar.Header{Typeflag: tar.TypeReg, Name: "/outside"},
				`archive entry "/outside" is not a local path`),
			Entry("a directory outside the folder",
				tar.Header{Typeflag: tar.TypeDir, Name: "../outside/"},
				"is not a local path"),
			Entry("a symbolic link",
				tar.Header{Typeflag: tar.TypeSymlink, Name: "a", Linkname: "/etc"},
				`archive entry "a" is not a directory or a file`),
			Entry("a hard link",
				tar.Header{Typeflag: tar.TypeLink, Name: "a", Linkname: "/etc/hosts"},
				`archive entry "a" is not a directory or a file`),
			Entry("a device",
				tar.Header{Typeflag: tar.TypeChar, Name: "a"},
				`archive entry "a" is not a directory or a file`),
		)
		It("Should refuse the same file twice", func(ctx SpecContext) {
			Expect(extract(ctx, archive(
				file("data.json", `{"files":2,"size":2}`),
				file("a", "1"),
				file("a", "2"),
			))).To(MatchError(os.ErrExist))
			Expect(read("a")).To(Equal("1"))
		})
		It("Should refuse a disk with too little free space", func(ctx SpecContext) {
			stream := MustSucceed(storage.OpenStream(bytes.NewReader(send(ctx, nil))))
			Expect(stream.Extract(ctx, storage.ExtractConfig{
				To:          to,
				DiskReserve: new(telem.Size(1 << 60)),
			})).To(matchNoRoom)
			Expect(os.ReadDir(to)).To(BeEmpty())
		})
		It("Should stop when its context ends", func(ctx SpecContext) {
			stream := MustSucceed(storage.OpenStream(bytes.NewReader(send(ctx, nil))))
			ctx2, cancel := context.WithCancel(ctx)
			cancel()
			Expect(stream.Extract(
				ctx2,
				storage.ExtractConfig{To: to, DiskReserve: new(telem.Size)},
			)).To(MatchError(context.Canceled))
		})
		It("Should need a directory", func(ctx SpecContext) {
			stream := MustSucceed(storage.OpenStream(bytes.NewReader(send(ctx, nil))))
			Expect(stream.Extract(ctx)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("to: required")),
			))
		})
	})

	Describe("CheckRoom", func() {
		It("Should keep the reserve free", func() {
			Expect(storage.CheckRoom(to, telem.Kilobyte, new(telem.Size))).To(Succeed())
			Expect(storage.CheckRoom(to, 1<<60, new(telem.Size))).To(matchNoRoom)
			Expect(storage.CheckRoom(to, 0, new(telem.Size(1<<60)))).To(matchNoRoom)
		})
		It("Should fail for a folder that does not exist", func() {
			Expect(storage.CheckRoom(filepath.Join(to, "none"), 0, nil)).
				To(MatchError(ContainSubstring("failed to read the free space of")))
		})
	})
})

type tarEntry struct {
	content string
	tar.Header
}

func file(name, content string) tarEntry {
	return tarEntry{
		Typeflag: tar.TypeReg,
		Name:     name,
		Mode:     0o600,
		Size:     int64(len(content)),
		content:  content,
	}
}

func archive(entries ...tarEntry) io.Reader {
	GinkgoHelper()
	out := &bytes.Buffer{}
	tw := tar.NewWriter(out)
	for _, entry := range entries {
		Expect(tw.WriteHeader(&entry.Header)).To(Succeed())
		Expect(tw.Write([]byte(entry.content))).To(Equal(len(entry.content)))
	}
	Expect(tw.Close()).To(Succeed())
	return out
}
