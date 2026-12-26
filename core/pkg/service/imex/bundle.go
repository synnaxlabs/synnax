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
	"cmp"
	"slices"
	"strconv"

	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/filename"
	"github.com/synnaxlabs/x/set"
)

// ManifestBaseName is the manifest's filename without an extension. The codec supplies
// the extension, so every serialization has one recognition point.
const ManifestBaseName = "manifest"

// Manifest is the body of the manifest file at a bundle's root. Membership is inferred
// from the files beside the manifest, so it names no members.
type Manifest struct {
	// Version governs the manifest schema and the bundle's layout rules.
	Version uint8 `json:"version"`
	// Type is the bundle kind, letting an endpoint reject a bundle of another kind.
	Type string `json:"type"`
	// Name is the exported resource's name, which an import gives the resource it
	// creates.
	Name string `json:"name"`
}

// SortResources orders resources by name and then by ID. Bundle walks sort each
// directory's members with it before claiming filenames, so Claims assigns numeric
// suffixes deterministically across exports.
func SortResources(resources []resource.Resource) {
	slices.SortFunc(resources, func(a, b resource.Resource) int {
		return cmp.Or(
			cmp.Compare(a.Name, b.Name),
			cmp.Compare(a.ID.String(), b.ID.String()),
		)
	})
}

// Claims names the files and directories of one bundle directory. Names are folded
// before comparison so a bundle extracts safely on case-insensitive file systems.
type Claims struct {
	// taken holds the folded names in use, reserved or claimed.
	taken set.Set[string]
}

// NewClaims returns a claim set for one bundle directory. reserved lists filenames
// that no member may take.
func NewClaims(reserved ...string) *Claims {
	c := &Claims{taken: make(set.Set[string], len(reserved))}
	for _, name := range reserved {
		c.taken.Add(filename.Fold(name))
	}
	return c
}

// File returns the filename of the member named name and takes it: the name folded to
// lowercase and made safe for a disk, then extension. A taken filename gains a numeric
// suffix before the extension. The true name of the member is in its file. It returns a
// validation error for an extension that leaves no room for a name.
func (c *Claims) File(name, extension string) (string, error) {
	return c.claim(filename.Fold(name), extension)
}

// Directory returns the directory name of the folder named name and takes it, with a
// numeric suffix when it is taken. It keeps the case of name, since an import names the
// folder after its directory.
func (c *Claims) Directory(name string) (string, error) { return c.claim(name, "") }

// Folder returns the directory name of the folder of a tree named name and takes it:
// the name folded to lowercase and made safe for a disk, with a numeric suffix when it
// is taken. The true name of a folder that has another name on the disk goes in its
// FolderFilename.
func (c *Claims) Folder(name string) (string, error) {
	return c.claim(filename.Fold(name), "")
}

func (c *Claims) claim(name, extension string) (string, error) {
	safe, err := filename.Sanitize(name, extension)
	if err != nil {
		return "", err
	}
	claimed := safe
	for n := 1; c.taken.Contains(filename.Fold(claimed)); n++ {
		claimed = filename.WithSuffix(safe, " ("+strconv.Itoa(n)+")", extension)
	}
	c.taken.Add(filename.Fold(claimed))
	return claimed, nil
}
