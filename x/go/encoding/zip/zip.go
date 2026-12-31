// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package zip encodes a namespace of named files into a zip archive.
package zip

import (
	"archive/zip"
	"bytes"
	"io"
	"io/fs"
	"maps"
	"math"
	"slices"
	"strings"

	"github.com/synnaxlabs/x/encoding"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// Files maps entry names to file contents. A name is a relative path from the archive
// root in forward-slash form; directories exist only as prefixes of entry names, which
// the Codec enforces.
type Files = map[string][]byte

// maxDecodedSize caps the total decompressed size of an archive Decode accepts,
// guarding against zip bombs. Enforced while reading, so a lying size header cannot
// bypass it.
const maxDecodedSize = 64 << 20

// Codec encodes a Files value into a zip archive with one entry per file and decodes
// such an archive back into a *Files. Entries are written in sorted name order, so
// equal Files always encode to equal bytes. Decode tolerates archives re-zipped by
// desktop archivers: it skips directory entries and macOS metadata (__MACOSX trees,
// ._* files, .DS_Store) and unwraps root directories all entries share. A value of
// another type fails, and an invalid remaining entry name, two entries under one
// name, or contents decompressing past a fixed 64 MiB cap, returns an error wrapping
// validate.ErrValidation.
var Codec http.Codec = codec{}

type codec struct{}

var _ http.SizedDecoder = codec{}

func (codec) ContentType() string { return "application/zip" }

func (c codec) Encode(value any) ([]byte, error) {
	var buf bytes.Buffer
	if err := c.EncodeStream(&buf, value); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (codec) EncodeStream(w io.Writer, value any) error {
	files, ok := value.(Files)
	if !ok {
		return encoding.SugarEncodingError(
			value, errors.New("value is not zip.Files"),
		)
	}
	// Every name is checked before the first entry is written, so a rejected archive
	// leaves no partial output on w.
	names := slices.Sorted(maps.Keys(files))
	for _, name := range names {
		if err := validateEntryName(name); err != nil {
			return err
		}
	}
	zw := zip.NewWriter(w)
	for _, name := range names {
		f, err := zw.Create(name)
		if err != nil {
			return encoding.SugarEncodingError(value, err)
		}
		if _, err = f.Write(files[name]); err != nil {
			return encoding.SugarEncodingError(value, err)
		}
	}
	return encoding.SugarEncodingError(value, zw.Close())
}

// DecodedSize returns the total size that the directory of the archive states for its
// entries. The archive reader fails on an entry larger than its stated size.
func (codec) DecodedSize(data []byte) int64 {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return 0
	}
	var size uint64
	for _, f := range zr.File {
		if f.UncompressedSize64 > math.MaxInt64-size {
			return math.MaxInt64
		}
		size += f.UncompressedSize64
	}
	return int64(size)
}

func (codec) Decode(data []byte, value any) error {
	files, ok := value.(*Files)
	if !ok {
		return encoding.SugarDecodingError(value, errors.New("value is not *zip.Files"))
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return encoding.SugarDecodingError(value, err)
	}
	entries := make([]*zip.File, 0, len(zr.File))
	names := make([]string, 0, len(zr.File))
	for _, f := range zr.File {
		if strings.HasSuffix(f.Name, "/") || junk(f.Name) {
			continue
		}
		entries = append(entries, f)
		names = append(names, f.Name)
	}
	stripSharedRoot(names)
	decoded := make(Files, len(entries))
	seen := make(set.Set[string], len(entries))
	remaining := int64(maxDecodedSize)
	for i, f := range entries {
		name := names[i]
		if err := validateEntryName(name); err != nil {
			return err
		}
		if seen.Contains(name) {
			return errors.Wrapf(
				validate.ErrValidation, "filename %q repeats an earlier entry", name,
			)
		}
		seen.Add(name)
		rc, err := f.Open()
		if err != nil {
			return encoding.SugarDecodingError(value, err)
		}
		// The extra byte past the budget distinguishes an archive exactly at the limit
		// from one over it.
		contents, err := io.ReadAll(io.LimitReader(rc, remaining+1))
		if err = errors.Combine(err, rc.Close()); err != nil {
			return encoding.SugarDecodingError(value, err)
		}
		if int64(len(contents)) > remaining {
			return errors.Wrapf(
				validate.ErrValidation,
				"archive contents decompress past the %d byte limit", maxDecodedSize,
			)
		}
		remaining -= int64(len(contents))
		decoded[name] = contents
	}
	*files = decoded
	return nil
}

// junk reports whether name is archiver metadata rather than content: the __MACOSX
// tree, AppleDouble ._* files, and .DS_Store.
func junk(name string) bool {
	if name == "__MACOSX" || strings.HasPrefix(name, "__MACOSX/") {
		return true
	}
	base := name[strings.LastIndexByte(name, '/')+1:]
	return base == ".DS_Store" || strings.HasPrefix(base, "._")
}

// stripSharedRoot trims directory prefixes shared by every name in place: while all
// names sit under one top-level directory, that directory is dropped. Desktop archivers
// produce this shape by zipping a folder rather than its contents.
func stripSharedRoot(names []string) {
	for len(names) > 0 {
		i := strings.IndexByte(names[0], '/')
		if i < 0 {
			return
		}
		root := names[0][:i+1]
		for _, name := range names[1:] {
			if !strings.HasPrefix(name, root) {
				return
			}
		}
		for j, name := range names {
			names[j] = strings.TrimPrefix(name, root)
		}
	}
}

func (c codec) DecodeStream(r io.Reader, value any) error {
	data, err := io.ReadAll(r)
	if err != nil {
		return encoding.SugarDecodingError(value, err)
	}
	return c.Decode(data, value)
}

// validateEntryName returns an error wrapping validate.ErrValidation when name is not
// a relative forward-slash path of non-empty segments — the fs.ValidPath rules, minus
// the "." root, which addresses a directory — or when it holds a backslash. It names
// the offender itself rather than going through encoding.SugarEncodingError, which
// names only the type.
func validateEntryName(name string) error {
	if name == "" {
		return errors.Wrap(validate.ErrValidation, "filename is empty")
	}
	if strings.Contains(name, `\`) {
		return errors.Wrapf(
			validate.ErrValidation, "filename %q holds a backslash", name,
		)
	}
	if name == "." || !fs.ValidPath(name) {
		return errors.Wrapf(
			validate.ErrValidation, "filename %q is not a valid relative path", name,
		)
	}
	return nil
}
