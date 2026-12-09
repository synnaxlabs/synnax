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
	"os"
	"path/filepath"

	"github.com/synnaxlabs/x/errors"
)

// ReadGates reads the gated modules and usages of the JSON file at path, which holds
// {"gated": [...]}. A key the file should not hold, such as a pending list, is an
// error.
func ReadGates(path string) ([]Gate, error) {
	var file struct {
		Gated []Gate `json:"gated"`
	}
	if err := decodeStrict(path, &file); err != nil {
		return nil, err
	}
	return file.Gated, nil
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
		if err := decodeStrict(path, &entries); err != nil {
			return nil, err
		}
		all = append(all, entries...)
	}
	return all, nil
}

func decodeStrict(path string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	return errors.Wrap(dec.Decode(v), path)
}
