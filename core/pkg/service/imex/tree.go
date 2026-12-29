// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package imex

import (
	"bytes"
	"encoding/json/v2"
	"slices"
	"strconv"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// FolderFilename is the name of the file that holds the true name of a folder of a tree
// and its retention rule. A folder has the file when the name of its directory differs
// from its own, or when it has a rule.
const FolderFilename = "folder.json"

const (
	// FormatFilename is the name of the file at the root of a tree that holds the
	// format of its files.
	FormatFilename = "synnax.json"
	// treeFormat is the newest format of a tree, which an export writes.
	treeFormat = 1
)

// treeHeader is the content of the file at the root of a tree.
type treeHeader struct {
	// Format is the format of the files. Zero means that the file holds none.
	Format int `json:"format"`
}

// TreeFormat returns the file at the root of a tree.
func TreeFormat() (Envelope, error) {
	encoded, err := json.Marshal(treeHeader{Format: treeFormat})
	return Envelope{encoded: encoded}, err
}

// CheckTreeFormat returns a path-scoped validation error unless text, the file at the
// root of a tree, holds a format that this Core reads.
func CheckTreeFormat(text string) error {
	var h treeHeader
	if err := json.Unmarshal([]byte(text), &h, decodeOptions); err != nil {
		return errors.Wrapf(validate.ErrValidation, "invalid file: %v", err)
	}
	if h.Format < 1 {
		return newFieldError("format", "must be a number from 1 to %d", treeFormat)
	}
	if h.Format > treeFormat {
		return newFieldError(
			"format",
			"format %d is newer than this Core, which reads up to format %d; "+
				"update the Core",
			h.Format,
			treeFormat,
		)
	}
	return nil
}

// Folder returns the file that holds name, the true name of a folder of a tree.
func Folder(name string) (Envelope, error) {
	encoded, err := json.Marshal(struct {
		Name string `json:"name"`
	}{Name: name})
	return Envelope{Name: name, encoded: encoded}, err
}

// Pack returns the one file that holds envs, the files of the records of one type in a
// folder: the fields before the name once, such as the version and the type, then the
// list named list (Format.List). An entry of the list is the file of a record without
// those fields. The entries keep the order of envs. It fails when two of envs hold
// another value in one of those fields. Freeze must have returned each of envs.
func Pack(list string, envs []Envelope) (Envelope, error) {
	if len(envs) == 0 {
		return Envelope{}, errors.New("a list file needs at least one record")
	}
	var headers []child
	entries := make([]child, 0, len(envs))
	for _, env := range envs {
		fields, err := childrenOf(env.encoded)
		if err != nil {
			return Envelope{}, err
		}
		i := slices.IndexFunc(fields, func(c child) bool { return c.name == "name" })
		if headers, err = addHeaders(headers, fields[:i]); err != nil {
			return Envelope{}, err
		}
		entry, err := joined('{', fields[i:])
		if err != nil {
			return Envelope{}, err
		}
		entries = append(entries, child{name: anyStep, value: entry})
	}
	value, err := joined('[', entries)
	if err != nil {
		return Envelope{}, err
	}
	encoded, err := joined('{', append(headers, child{name: list, value: value}))
	if err != nil {
		return Envelope{}, err
	}
	return Envelope{
		Version: envs[0].Version, Type: envs[0].Type, encoded: encoded,
	}, nil
}

// addHeaders returns headers with each of fields that it does not hold. It fails when
// it holds one with another value.
func addHeaders(headers, fields []child) ([]child, error) {
	for _, c := range fields {
		i := slices.IndexFunc(headers, func(h child) bool { return h.name == c.name })
		if i < 0 {
			headers = append(headers, c)
		} else if !bytes.Equal(headers[i].value, c.value) {
			return nil, errors.Newf(
				"a list file holds one %s, but its records have %s and %s",
				c.name, headers[i].value, c.value,
			)
		}
	}
	return headers, nil
}

// Unpack returns the text of the file of each record in the list that format names, in
// order. The file of each part that an entry holds, format.Part and then those of
// parts, follows the file of its record. Unpack undoes Pack. It returns a path-scoped
// validation error when the file has no such list, an entry is not an object or holds
// its own version or type, a part is not one that Part.Join writes, or two entries have
// one name. e must have been unmarshaled.
func (e *Envelope) Unpack(format Format, parts ...Part) ([]string, error) {
	fields, err := childrenOf(e.raw)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(fields, func(c child) bool { return c.name == format.List })
	if i < 0 || fields[i].value.Kind() != '[' {
		return nil, newFieldError(format.List, "must be a list")
	}
	entries, err := childrenOf(fields[i].value)
	if err != nil {
		return nil, err
	}
	if format.Part != nil {
		parts = append([]Part{*format.Part}, parts...)
	}
	headers := slices.DeleteFunc(fields, func(c child) bool {
		return !isListHeader(c.name, parts)
	})
	texts := make([]string, 0, len(entries))
	names := make(set.Set[string], len(entries))
	for i, entry := range entries {
		files, name, err := unpackEntry(headers, entry, parts)
		if err == nil && name != "" && names.Contains(name) {
			err = newFieldError("name", "another entry has the name %q", name)
		}
		if err != nil {
			return nil, validate.PathedError(err, format.List, strconv.Itoa(i))
		}
		names.Add(name)
		texts = append(texts, files...)
	}
	return texts, nil
}

// isListHeader reports whether the field name stands once, beside a list whose entries
// can hold parts.
func isListHeader(name string, parts []Part) bool {
	return name == "version" || name == "type" ||
		slices.ContainsFunc(
			parts,
			func(p Part) bool { return name == p.VersionField() },
		)
}

// unpackEntry returns the files of the records that entry holds, and the name of the
// first one, or "" when it has none.
func unpackEntry(
	headers []child,
	entry child,
	parts []Part,
) (files []string, name string, err error) {
	if entry.value.Kind() != '{' {
		return nil, "", errors.Wrap(validate.ErrValidation, "must be an object")
	}
	fields, err := childrenOf(entry.value)
	if err != nil {
		return nil, "", err
	}
	for _, c := range fields {
		switch {
		case isListHeader(c.name, parts):
			return nil, "", newFieldError(
				c.name, "the %s stands once, at the top of the file", c.name,
			)
		case c.name == "name" && c.value.Kind() == '"':
			if name, err = c.text(); err != nil {
				return nil, "", err
			}
		}
	}
	records := [][]child{slices.Concat(headers, fields)}
	for _, p := range parts {
		record, part, err := p.split(records[0])
		if err != nil {
			return nil, "", err
		}
		records[0] = record
		if part != nil {
			records = append(records, part)
		}
	}
	files = make([]string, len(records))
	for i, fields := range records {
		text, err := joined('{', fields)
		if err != nil {
			return nil, "", err
		}
		files[i] = string(text)
	}
	return files, name, nil
}
