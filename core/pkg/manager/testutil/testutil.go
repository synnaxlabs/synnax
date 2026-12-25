// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil makes archives of a management tool for specs, and files that no
// program can remove.
package testutil

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing/fstest"

	"github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/x/testutil"
)

// Paths returns the folders of the archive of the tool, and the paths of the program
// and
// the version in it.
func Paths() (folders []string, program, version string) {
	if runtime.GOOS == "windows" {
		return nil, "synnax-manager.exe", "version"
	}
	const contents = "Synnax Core.app/Contents"
	return []string{
		"Synnax Core.app", contents, contents + "/MacOS", contents + "/Resources",
	}, contents + "/MacOS/synnax-manager", contents + "/Resources/version"
}

// Pack returns a file system that holds an archive of entries. content holds the bytes
// of the entries that are files, by name.
func Pack(content map[string][]byte, entries ...tar.Header) fstest.MapFS {
	ginkgo.GinkgoHelper()
	var out bytes.Buffer
	zipped := MustSucceed(gzip.NewWriterLevel(&out, gzip.BestSpeed))
	archive := tar.NewWriter(zipped)
	for _, entry := range entries {
		entry.Size = int64(len(content[entry.Name]))
		Expect(archive.WriteHeader(&entry)).To(Succeed())
		MustSucceed(archive.Write(content[entry.Name]))
	}
	Expect(archive.Close()).To(Succeed())
	Expect(zipped.Close()).To(Succeed())
	return fstest.MapFS{"manager.tar.gz": &fstest.MapFile{Data: out.Bytes()}}
}

// PackTool returns a file system with the archive of the tool in the given version,
// which starts program.
func PackTool(version string, program []byte) fstest.MapFS {
	ginkgo.GinkgoHelper()
	folders, programPath, versionPath := Paths()
	entries := make([]tar.Header, 0, len(folders)+2)
	for _, folder := range folders {
		entries = append(entries, tar.Header{
			Name: folder + "/", Typeflag: tar.TypeDir, Mode: 0o700,
		})
	}
	return Pack(
		map[string][]byte{
			programPath: program,
			versionPath: []byte(version + "\n"),
		},
		append(
			entries,
			tar.Header{Name: programPath, Typeflag: tar.TypeReg, Mode: 0o700},
			tar.Header{Name: versionPath, Typeflag: tar.TypeReg, Mode: 0o600},
		)...,
	)
}

// Hold keeps every program from moving or removing the file at path until release. On
// macOS, path can also be a folder.
func Hold(path string) (release func()) {
	ginkgo.GinkgoHelper()
	if runtime.GOOS == "windows" {
		// Go opens a file without the right of others to move or remove it.
		f := MustSucceed(os.Open(filepath.Clean(path)))
		release = func() { Expect(f.Close()).To(Succeed()) }
	} else {
		lock := func(flag string) {
			ginkgo.GinkgoHelper()
			Expect(exec.Command("chflags", flag, path).Run()).To(Succeed())
		}
		lock("uchg")
		release = func() { lock("nouchg") }
	}
	release = sync.OnceFunc(release)
	// The system removes the folder of a spec after it.
	ginkgo.DeferCleanup(release)
	return release
}
