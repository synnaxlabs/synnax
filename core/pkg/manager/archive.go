// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows || darwin

package manager

import (
	"archive/tar"
	"compress/gzip"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"

	"github.com/synnaxlabs/x/errors"
)

// archivePath is the path of the archive that the build puts into the Core.
const archivePath = "manager.tar.gz"

// readArchive calls visit with each folder and file of the archive in fsys, until visit
// returns false. It returns an error that wraps fs.ErrNotExist when there is no
// archive.
func readArchive(
	fsys fs.FS,
	visit func(header *tar.Header, content io.Reader) (more bool, err error),
) (err error) {
	f, err := fsys.Open(archivePath)
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, f.Close()) }()
	unzipped, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, unzipped.Close()) }()
	entries := tar.NewReader(unzipped)
	for {
		header, err := entries.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		header.Name = path.Clean(header.Name)
		if header.Typeflag != tar.TypeDir && header.Typeflag != tar.TypeReg {
			return errors.Newf("%s is not a folder or a file", header.Name)
		}
		if more, err := visit(header, entries); err != nil || !more {
			return err
		}
	}
}

// archiveVersion returns the version of the tool in the archive of fsys.
func archiveVersion(fsys fs.FS) (string, error) {
	var version string
	err := readArchive(
		fsys,
		func(header *tar.Header, content io.Reader) (bool, error) {
			if header.Name != versionPath {
				return true, nil
			}
			data, err := io.ReadAll(content)
			version = strings.TrimSpace(string(data))
			return false, err
		},
	)
	if err != nil {
		return "", err
	}
	if version == "" {
		return "", errors.New("the archive of the management tool has no version")
	}
	return version, nil
}

// unpack writes the archive of fsys to the folder dir. It sets the permissions of each
// folder and file, because the service has a permission mask that hides new files from
// the users.
func unpack(fsys fs.FS, dir string) (err error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, root.Close()) }()
	return readArchive(
		fsys,
		func(header *tar.Header, content io.Reader) (bool, error) {
			if header.Typeflag == tar.TypeDir {
				if err := root.MkdirAll(header.Name, 0o755); err != nil {
					return false, err
				}
				return true, root.Chmod(header.Name, 0o755)
			}
			mode := os.FileMode(0o644)
			if header.FileInfo().Mode()&0o100 != 0 {
				mode = 0o755
			}
			return true, writeFile(root, header.Name, content, mode)
		},
	)
}

func writeFile(
	root *os.Root,
	name string,
	content io.Reader,
	mode os.FileMode,
) (err error) {
	f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, f.Close()) }()
	if _, err = io.Copy(f, content); err != nil {
		return err
	}
	return root.Chmod(name, mode)
}
