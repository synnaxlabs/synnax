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
		if err = writeEntry(tw, fsys, file); err != nil {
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

func writeEntry(tw *tar.Writer, fsys xfs.FS, name string) (err error) {
	f, err := fsys.Open(name, os.O_RDONLY)
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, f.Close()) }()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	return writeFile(tw, name, info.Size(), f)
}

// writeFile writes the file name, which holds the size bytes of r.
func writeFile(tw *tar.Writer, name string, size int64, r io.Reader) error {
	if err := tw.WriteHeader(&tar.Header{
		Typeflag: tar.TypeReg,
		Name:     name,
		Mode:     0o600,
		Size:     size,
	}); err != nil {
		return err
	}
	_, err := io.Copy(tw, r)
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

// extractArchive writes each entry of the tar archive in r that keep accepts to dst. It
// returns an error for an entry that entryPath refuses.
func extractArchive(r io.Reader, dst xfs.FS, keep func(entry string) bool) error {
	return visitArchive(r, keep, func(entry string, dir bool, r io.Reader) error {
		if dir {
			_, err := dst.Sub(entry)
			return err
		}
		return extractFile(r, dst, entry)
	})
}

// visitArchive calls visit with each entry of the tar archive in r that keep accepts:
// its path, whether it is a directory, and its data. It returns an error for an entry
// that entryPath refuses, and the first error of visit.
func visitArchive(
	r io.Reader,
	keep func(entry string) bool,
	visit func(entry string, dir bool, r io.Reader) error,
) error {
	tr := tar.NewReader(r)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		entry, err := entryPath(hdr)
		if err != nil {
			return err
		}
		if !keep(entry) {
			continue
		}
		if err = visit(entry, hdr.Typeflag == tar.TypeDir, tr); err != nil {
			return err
		}
	}
}

// entryPath returns the path of the archive entry hdr. It returns an error for an entry
// that is not a directory or a file, and for a path that can leave its directory.
func entryPath(hdr *tar.Header) (string, error) {
	entry := strings.TrimSuffix(hdr.Name, "/")
	if !filepath.IsLocal(entry) || path.Clean(entry) != entry {
		return "", errors.Newf("archive entry %q is not a local path", hdr.Name)
	}
	if hdr.Typeflag != tar.TypeDir && hdr.Typeflag != tar.TypeReg {
		return "", errors.Newf(
			"archive entry %q is not a directory or a file",
			hdr.Name,
		)
	}
	return entry, nil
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
