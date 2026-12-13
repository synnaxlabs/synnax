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
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	xfs "github.com/synnaxlabs/x/io/fs"
)

// layoutFile matches the path of each file of the pointer log layout.
var layoutFile = regexp.MustCompile(
	`^([0-9a-f]{16}\.(head|log|part)|\d+/(channel|[0-9a-f]{16}\.(seg|chk)))$`,
)

// layoutFiles returns the paths of the files of the pointer log layout in fs, sorted.
func layoutFiles(fs xfs.FS) []string {
	GinkgoHelper()
	var files []string
	for name := range filesOf(fs) {
		if layoutFile.MatchString(name) {
			files = append(files, name)
		}
	}
	slices.Sort(files)
	return files
}

// unsteadyFS gives a file whose reads at the path name never agree: each read of it
// flips its bytes by another mask.
type unsteadyFS struct {
	xfs.FS
	name string
}

func (f unsteadyFS) Sub(dir string) (xfs.FS, error) {
	sub, err := f.FS.Sub(dir)
	if err != nil {
		return nil, err
	}
	name, ok := strings.CutPrefix(f.name, path.Clean(dir)+"/")
	if path.Clean(dir) == "." {
		name, ok = f.name, true
	}
	if !ok {
		return sub, nil
	}
	return unsteadyFS{FS: sub, name: name}, nil
}

func (f unsteadyFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || name != f.name {
		return file, err
	}
	return &unsteadyFile{File: file}, nil
}

type unsteadyFile struct {
	xfs.File
	reads byte
}

func (f *unsteadyFile) ReadAt(p []byte, off int64) (int, error) {
	n, err := f.File.ReadAt(p, off)
	f.reads++
	for i := range p[:n] {
		p[i] ^= f.reads
	}
	return n, err
}

var _ = Describe("Database identity", func() {
	It("Should report the conversion of the old layout at the first open only, with "+
		"an identity that a reopen keeps", func(ctx SpecContext) {
		disk := xfs.NewMem()
		Expect(oldlayout.Write(disk, oldRootOf("one-writer")...)).To(Succeed())
		db, closeDB := openConverted(ctx, disk)
		id := db.Identity()
		Expect(id.DB).ToNot(BeZero())
		Expect(id.Converted).To(BeTrue())
		Expect(id.Unread).To(BeEmpty())
		closeDB()

		db, closeDB = openConverted(ctx, disk, cesium.WithIdentity(id.DB))
		Expect(db.Identity()).To(Equal(cesium.Identity{DB: id.DB}))
		closeDB()
		Expect(slices.Collect(maps.Keys(filesOf(disk)))).
			ToNot(ContainElement(HaveSuffix(".undone")))
	})

	It("Should give a new database on the pointer log an identity and report no "+
		"conversion", func(ctx SpecContext) {
		disk := xfs.NewMem()
		db, closeDB := openConverted(ctx, disk)
		id := db.Identity()
		Expect(id.DB).ToNot(BeZero())
		Expect(id.Converted).To(BeFalse())
		closeDB()

		db, closeDB = openConverted(ctx, disk, cesium.WithIdentity(id.DB))
		Expect(db.Identity()).To(Equal(cesium.Identity{DB: id.DB}))
		closeDB()
	})

	It("Should report no identity on the old layout", func(ctx SpecContext) {
		db := openDBOnFS(ctx, xfs.NewMem())
		Expect(db.Identity()).To(Equal(cesium.Identity{}))
		Expect(db.Close()).To(Succeed())
	})

	It("Should report each old file that the conversion left unread, with the time "+
		"range of its samples", func(ctx SpecContext) {
		root := oldRootOf("three-samples")
		disk := xfs.NewMem()
		Expect(oldlayout.Write(disk, root...)).To(Succeed())
		// The conversion reads the stamps of an index, and the data that its one file
		// timed goes with it.
		db, closeDB := openConverted(ctx, unsteadyFS{FS: disk, name: "1/1.domain"})
		id := db.Identity()
		Expect(id.Converted).To(BeTrue())
		Expect(id.Unread).To(Equal([]cesium.UnreadFile{{
			Channel:   1,
			Name:      "1/1.domain",
			TimeRange: root[0].Pointers[0].TimeRange,
		}}))
		Expect(bytesOf(ctx, db, keysOf(root))).To(Equal(map[cesium.ChannelKey][]byte{
			1: {},
			2: {},
		}))
		closeDB()
	})

	It("Should convert the old layout again after an undo, with the samples that the "+
		"old layout wrote since and none that the pointer log wrote", func(
		ctx SpecContext,
	) {
		root := oldRootOf("three-samples")
		disk := xfs.NewMem()
		Expect(oldlayout.Write(disk, root...)).To(Succeed())
		db, closeDB := openConverted(ctx, disk)
		first := db.Identity().DB
		writeSamples(ctx, db, 10, 1, 2)
		closeDB()
		files := layoutFiles(disk)
		Expect(files).To(ContainElements("0000000000000001.head", "1/channel"))

		Expect(cesium.UndoPointerLog(disk)).To(Equal(first))
		Expect(layoutFiles(disk)).To(BeEmpty())
		for _, file := range files {
			Expect(disk.Exists(fmt.Sprintf("%s.%016x.undone", file, first))).
				To(BeTrue(), file)
		}

		old := openDBOnFS(ctx, disk)
		writeSamples(ctx, old, 20, 1, 2)
		held := bytesOf(ctx, old, keysOf(root))
		Expect(old.Close()).To(Succeed())

		db, closeDB = openConverted(ctx, disk)
		id := db.Identity()
		Expect(id.Converted).To(BeTrue())
		Expect(id.DB).ToNot(Equal(first))
		Expect(bytesOf(ctx, db, keysOf(root))).To(Equal(held))
		closeDB()
	})
})
