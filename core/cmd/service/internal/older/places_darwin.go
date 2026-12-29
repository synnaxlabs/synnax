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
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/synnaxlabs/x/errors"
)

// Places are where Find searches for folders named synnax-data, beside one directly in
// the home folder.
type Places struct {
	// Spotlight is the path of the program that asks the index of macOS. A walk through
	// the folders would make macOS ask the person about each private one. When it is
	// empty, Find does not search.
	Spotlight string
}

func systemPlaces() (Places, error) {
	return Places{Spotlight: "/usr/bin/mdfind"}, nil
}

func (c Config) findFolders(ctx context.Context, found func(candidate)) error {
	// The index can be off. A new Terminal starts in the home folder.
	found(candidate{path: filepath.Join(c.Home, dataName)})
	if c.Places.Spotlight == "" {
		return nil
	}
	cmd := exec.CommandContext(
		ctx, c.Places.Spotlight, "-0", "kMDItemFSName == '"+dataName+"'",
	)
	out, err := cmd.Output()
	if err != nil {
		return errors.Combine(err, ctx.Err())
	}
	for path := range strings.SplitSeq(string(out), "\x00") {
		if filepath.IsAbs(path) {
			found(candidate{path: filepath.Clean(path)})
		}
	}
	return nil
}
