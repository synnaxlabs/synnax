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

// tempSuffix is the suffix of the file of the bytes of old data file N.domain before an
// old compaction. The compaction copies the live bytes of N to N.domain_gc, renames
// N.domain to N.domain_temp, renames the copy to N.domain, then removes N.domain_temp,
// with no sync. So a power loss can leave N.domain_temp as the only copy of the bytes
// that the old pointers of N match.
const tempSuffix = "_temp"

// OldFS opens old data files of FS. Where N.domain is missing, it uses N.domain_temp,
// the only copy that a cut-short old compaction left. Where both names are missing, its
// error names N.domain.
type OldFS struct{ xfs.FS }

// Open opens the old data file name, or the file of its compaction that holds its
// bytes.
func (f OldFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if !errors.Is(err, os.ErrNotExist) {
		return file, err
	}
	file, tempErr := f.FS.Open(name+tempSuffix, flag)
	if errors.Is(tempErr, os.ErrNotExist) {
		return nil, err
	}
	return file, tempErr
}

// Stat returns the information of the file that Open opens for name.
func (f OldFS) Stat(name string) (xfs.FileInfo, error) {
	info, err := f.FS.Stat(name)
	if !errors.Is(err, os.ErrNotExist) {
		return info, err
	}
	info, tempErr := f.FS.Stat(name + tempSuffix)
	if errors.Is(tempErr, os.ErrNotExist) {
		return nil, err
	}
	return info, tempErr
}

// Remove removes the file that Open opens for name. It keeps N.domain_temp while
// N.domain exists, because Open then reads N.domain, and N.domain_temp can hold the
// only copy of bytes that an undo of the conversion needs.
func (f OldFS) Remove(name string) error {
	ok, err := f.Exists(name)
	if err != nil {
		return err
	}
	if !ok {
		name += tempSuffix
	}
	return f.FS.Remove(name)
}
