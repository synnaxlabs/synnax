// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package exports

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/synnaxlabs/x/errors"
)

// Gates is the content of the gates file.
type Gates struct {
	// Gated are the modules and usages whose findings Check returns beside a base.
	Gated []Gate `json:"gated"`
	// Kept are the identifiers whose caller is not Go code, such as the golangci-lint
	// plugin build, so that caller never lands. Check drops them like pending entries.
	Kept []Pending `json:"kept"`
}

// ReadGates reads the gates file at path, which holds {"gated": [...], "kept": [...]}.
// A key the file should not hold, such as a pending list, is an error.
func ReadGates(path string) (Gates, error) {
	var gates Gates
	dir, name := filepath.Split(path)
	if err := decodeStrict(os.DirFS(filepath.Clean(dir)), name, &gates); err != nil {
		return Gates{}, err
	}
	return gates, nil
}

// ReadPending reads the entries of every JSON file in dir. Each file holds a list of
// entries. A missing dir holds no entries. Anything in dir other than a JSON file, such
// as a subfolder from a branch name with a slash, is an error.
func ReadPending(dir string) ([]Pending, error) {
	files, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	fsys := os.DirFS(dir)
	var all []Pending
	for _, f := range files {
		path := filepath.Join(dir, f.Name())
		if f.IsDir() || filepath.Ext(f.Name()) != ".json" {
			return nil, errors.Newf(
				"%s: not a JSON file; name a pending file <caller>.json with no slash",
				path,
			)
		}
		var entries []Pending
		if err := decodeStrict(fsys, f.Name(), &entries); err != nil {
			return nil, err
		}
		all = append(all, entries...)
	}
	return all, nil
}

func decodeStrict(fsys fs.FS, name string, v any) error {
	data, err := fs.ReadFile(fsys, name)
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	return errors.Wrap(dec.Decode(v), name)
}
