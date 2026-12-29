// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package copy

import (
	"strconv"
	"strings"
	"uuid"

	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/x/set"
	xuuid "github.com/synnaxlabs/x/uuid"
)

// folder is a folder of copies on the other Core. Its parent has the zero key at the
// top.
type folder struct {
	key, parent group.Key
	name        string
}

// place is a channel here with the folders that hold its copy, from the top down.
type place struct {
	channel.Channel
	folders []folder
}

// in returns the folder that holds the copy.
func (p place) in() group.Key { return p.folders[len(p.folders)-1].key }

// names holds the names that are taken in each folder of the other Core. The zero key
// is the top, with the top of each project: a name at the top of Global is free in all.
type names map[group.Key]set.Set[string]

func (n names) add(in group.Key, name string) {
	if n[in] == nil {
		n[in] = make(set.Set[string])
	}
	n[in].Add(name)
}

// take returns name, or name with the first number that is free in the folder with key
// in, and takes it.
func (n names) take(in group.Key, name string) string {
	free := name
	for i := 1; n[in].Contains(free); i++ {
		free = name + " (" + strconv.Itoa(i) + ")"
	}
	n.add(in, free)
	return free
}

// rename gives the copy with name old in the folder with key in the wanted name, and
// returns the name that it gets. A copy that already has the wanted name with a number
// keeps it while the wanted name is taken.
func (n names) rename(in group.Key, old, wanted string) string {
	n[in].Remove(old)
	if n[in].Contains(wanted) && isNumbered(old, wanted) {
		n.add(in, old)
		return old
	}
	return n.take(in, wanted)
}

// isNumbered reports whether name is wanted with a number, as take makes it.
func isNumbered(name, wanted string) bool {
	number, ok := strings.CutPrefix(name, wanted+" (")
	if !ok {
		return false
	}
	number, ok = strings.CutSuffix(number, ")")
	_, err := strconv.Atoi(number)
	return ok && err == nil
}

// placeOf returns the place of the copy of c, whose project has the name project. The
// first folder has the cluster key of this Core as its key, and name as its name. Every
// other key comes from that one, so a folder that people move there stays the folder of
// its channels.
func (t *there) placeOf(c copied, name, project string) place {
	p := place{
		Channel: c.Channel,
		folders: []folder{{key: t.here, name: folderName(name)}},
	}
	add := func(key uuid.UUID, name string) {
		p.folders = append(p.folders, folder{
			key: xuuid.NewV5(t.here, key.String()), parent: p.in(), name: name,
		})
	}
	if c.path.Project != (uuid.UUID{}) {
		add(c.path.Project, folderName(project))
	}
	for _, g := range c.path.Folders {
		add(g.Key, g.Name)
	}
	return p
}

// folderName returns name as a folder of channels can have it. A '.' separates the
// parts of a path.
func folderName(name string) string { return strings.ReplaceAll(name, ".", "_") }
