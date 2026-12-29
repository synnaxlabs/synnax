// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package storage

import (
	"archive/tar"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
)

const archiveExt = ".tar"

// writeArchive writes the directories dirs and the files files of fsys to a new tar
// archive at name in fsys, then syncs it once. The directory entries keep an empty
// directory in the archive.
func writeArchive(fsys xfs.FS, name string, dirs, files []string) (err error) {
	f, err := fsys.Open(name, os.O_CREATE|os.O_WRONLY|os.O_TRUNC)
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, f.Close()) }()
	tw := tar.NewWriter(f)
	for _, dir := range dirs {
		if err = writeDir(tw, dir); err != nil {
			return err
		}
	}
	for _, file := range files {
		content, err := fsys.Open(file, os.O_RDONLY)
		if err != nil {
			return err
		}
		if err = writeFile(tw, file, content); err != nil {
			return err
		}
	}
	if err = tw.Close(); err != nil {
		return err
	}
	return f.Sync()
}

func writeDir(tw *tar.Writer, name string) error {
	return tw.WriteHeader(&tar.Header{
		Typeflag: tar.TypeDir,
		Name:     name + "/",
		Mode:     0o700,
	})
}

// writeFile writes the file f to tw under name, and closes f.
func writeFile(tw *tar.Writer, name string, f fs.File) (err error) {
	defer func() { err = errors.Combine(err, f.Close()) }()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if err = tw.WriteHeader(&tar.Header{
		Typeflag: tar.TypeReg,
		Name:     name,
		Mode:     0o600,
		Size:     info.Size(),
	}); err != nil {
		return err
	}
	_, err = io.Copy(tw, f)
	return err
}

// archiveHolds reports whether the archive at name in fsys holds the directory dir.
func archiveHolds(fsys xfs.FS, name, dir string) (held bool, err error) {
	f, err := fsys.Open(name, os.O_RDONLY)
	if err != nil {
		return false, err
	}
	defer func() {
		if err = errors.Combine(err, f.Close()); err != nil {
			held = false
		}
	}()
	tr := tar.NewReader(f)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if strings.HasPrefix(hdr.Name, dir+"/") {
			return true, nil
		}
	}
}

// extractArchive writes each entry of the tar archive at name in fsys that keep accepts
// to dst. It returns an error for such an entry that is not a directory or a file, and
// for any entry whose name is not a local path.
func extractArchive(
	fsys xfs.FS,
	name string,
	dst xfs.FS,
	keep func(entry string) bool,
) (err error) {
	f, err := fsys.Open(name, os.O_RDONLY)
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, f.Close()) }()
	tr := tar.NewReader(f)
	return readEntries(
		tr,
		keep,
		func(dir string) error {
			_, err := dst.Sub(dir)
			return err
		},
		func(file string, _ int64) error { return extractFile(tr, dst, file) },
	)
}

// readEntries calls dir or file with the name of each entry left in tr that keep
// accepts. file also gets the size, and reads the content from tr. readEntries returns
// an error for such an entry that is not a directory or a file, and for any entry whose
// name is not a local path.
func readEntries(
	tr *tar.Reader,
	keep func(entry string) bool,
	dir func(name string) error,
	file func(name string, size int64) error,
) error {
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		entry := strings.TrimSuffix(hdr.Name, "/")
		if !filepath.IsLocal(entry) {
			return errors.Newf("archive entry %q is not a local path", hdr.Name)
		}
		if !keep(entry) {
			continue
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			err = dir(entry)
		case tar.TypeReg:
			err = file(entry, hdr.Size)
		default:
			err = errors.Newf("archive entry %q is not a directory or a file", hdr.Name)
		}
		if err != nil {
			return err
		}
	}
}

func extractFile(r io.Reader, dst xfs.FS, name string) (err error) {
	if _, err = dst.Sub(path.Dir(name)); err != nil {
		return err
	}
	f, err := dst.Open(name, os.O_CREATE|os.O_WRONLY|os.O_TRUNC)
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, f.Close()) }()
	_, err = io.Copy(f, r)
	return err
}
