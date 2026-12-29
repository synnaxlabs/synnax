// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package older

import (
	"context"
	"io/fs"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// maxDepth is how many folders below the home folder a data folder can be. That is
// enough for one in a folder on a desktop that OneDrive keeps.
const maxDepth = 4

// Places are where Find searches for folders named synnax-data, beside the home folder.
type Places struct {
	// Disks are the top folders of the disks. Find does not look into their folders.
	Disks []string
}

func systemPlaces() (Places, error) {
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return Places{}, err
	}
	var p Places
	for i := range 26 {
		if mask&(1<<i) == 0 {
			continue
		}
		disk := string(rune('A'+i)) + `:\`
		name, err := windows.UTF16PtrFromString(disk)
		if err != nil {
			return Places{}, err
		}
		switch windows.GetDriveType(name) {
		case windows.DRIVE_FIXED, windows.DRIVE_REMOVABLE:
			p.Disks = append(p.Disks, disk)
		}
	}
	return p, nil
}

func (c Config) findFolders(ctx context.Context, found func(candidate)) error {
	for _, disk := range c.Places.Disks {
		found(candidate{path: filepath.Join(disk, dataName)})
	}
	return filepath.WalkDir(c.Home, func(path string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil && path == c.Home {
			return err
		}
		// Windows keeps folders in each home folder that nobody can read.
		if err != nil {
			return fs.SkipDir
		}
		if !d.IsDir() {
			return nil
		}
		if strings.EqualFold(d.Name(), dataName) {
			found(candidate{path: path})
			return fs.SkipDir
		}
		// AppData holds the files of programs, such as the Core of Synnax Desktop.
		if strings.EqualFold(d.Name(), "AppData") || c.depth(path) == maxDepth {
			return fs.SkipDir
		}
		return nil
	})
}

// depth returns how many folders path is below the home folder.
func (c Config) depth(path string) int {
	below := strings.TrimPrefix(path, filepath.Clean(c.Home))
	return strings.Count(below, string(filepath.Separator))
}
