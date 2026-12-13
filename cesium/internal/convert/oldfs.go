// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package convert

import (
	"os"

	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
)

// The suffixes of the files that an old compaction of data file N.domain leaves. It
// copies the live bytes of N to N.domain_gc, renames N.domain to N.domain_temp, renames
// the copy to N.domain, then removes N.domain_temp, with no sync. So a power loss can
// leave either file as the only copy of the bytes that the old pointers of N match.
const (
	// TempSuffix is the suffix of the file of the bytes of N before the compaction.
	TempSuffix = "_temp"
	// GCSuffix is the suffix of the copy of the live bytes of N.
	GCSuffix = "_gc"
)

// OldFS opens old data files of FS. Where N.domain is missing, it uses N.domain_temp,
// the only copy that a cut-short old compaction left. A later open moves that file to
// N.domain at any time, so each call tries N.domain, then N.domain_temp, then N.domain
// once more, and finds the file under either name.
type OldFS struct{ xfs.FS }

// Open opens the old data file name, or the file of its compaction that holds its
// bytes.
func (f OldFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if !errors.Is(err, os.ErrNotExist) {
		return file, err
	}
	file, err = f.FS.Open(name+TempSuffix, flag)
	if !errors.Is(err, os.ErrNotExist) {
		return file, err
	}
	return f.FS.Open(name, flag)
}

// Stat returns the information of the file that Open opens for name.
func (f OldFS) Stat(name string) (xfs.FileInfo, error) {
	info, err := f.FS.Stat(name)
	if !errors.Is(err, os.ErrNotExist) {
		return info, err
	}
	if info, err = f.FS.Stat(name + TempSuffix); !errors.Is(err, os.ErrNotExist) {
		return info, err
	}
	return f.FS.Stat(name)
}

// Remove removes old data file N under both names, N.domain_temp first, so a move into
// place that lands before or after it leaves no file. The caller removes N only once a
// delete has freed every segment of N, and each byte of N.domain_temp then belongs to a
// sample that a delete removed. Remove keeps N.domain_gc, which no read of N opens.
func (f OldFS) Remove(name string) error {
	if err := f.FS.Remove(name + TempSuffix); err != nil {
		return err
	}
	return f.FS.Remove(name)
}
