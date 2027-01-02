// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package session

import (
	"context"
	"fmt"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex/report"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
)

// KeyLink is a channel link that a file holds as the key of the channel, as each file
// of v0.62 and older does.
type KeyLink struct {
	// File is the name of the file.
	File string
	// Key is the key in the file.
	Key channel.Key
	// Path is the path of the channel that the link reaches on this Core. It is empty
	// when the import left the link empty, or when the importer cannot retrieve the
	// channel or a folder above it.
	Path string
	// Dropped is true when the import left the link empty.
	Dropped bool
}

// DropNew makes i leave a link empty when this Core gave its key to a channel after the
// upgrade from v0.62 (channel.LinkReader.DropNew). Use it for an import with no plan,
// where nobody saw which channel each key reaches.
func (i *Import) DropNew() { i.links.DropNew() }

// KeyLinks returns each link that a decoded file holds by key, once per file, in the
// order of the files and then of the keys.
func (i *Import) KeyLinks() ([]KeyLink, error) {
	var (
		links []KeyLink
		kept  []channel.Key
	)
	for _, f := range i.raw {
		for _, k := range f.keys {
			l := KeyLink{File: f.name, Key: k, Dropped: i.links.Dropped(k)}
			if !l.Dropped {
				kept = append(kept, k)
			}
			links = append(links, l)
		}
	}
	paths, err := i.channels.LinkPaths(i.ctx, i.snap, i.readable, kept...)
	if err != nil {
		return nil, err
	}
	for j, l := range links {
		links[j].Path = paths[l.Key]
	}
	return links, nil
}

// ReportKeyLinks writes one status that lists links, as report.Write does. The status
// takes the name of the record with id, which the import made in tx. ReportKeyLinks
// writes nothing when links is empty.
func ReportKeyLinks(
	ctx context.Context,
	tx gorp.Tx,
	opts imex.ImportOptions,
	statuses *status.Service,
	resources *resource.Service,
	ins alamos.Instrumentation,
	id resource.ID,
	links []KeyLink,
) error {
	if len(links) == 0 {
		return nil
	}
	names, err := resources.Names(ctx, tx, []resource.ID{id})
	if err != nil {
		return err
	}
	dropped, kept := lo.FilterReject(
		links, func(l KeyLink, _ int) bool { return l.Dropped },
	)
	var parts []string
	if len(kept) > 0 {
		parts = append(parts, listKeyLinks(
			"The file names the channels below by key, and a key can be another channel "+
				"on another Core. Check each one before you use it.",
			kept,
		))
	}
	if len(dropped) > 0 {
		parts = append(parts, listKeyLinks(
			"The import left out the links below, because this Core has no channel from "+
				"v0.62 with the key. Link each one again before you use it.",
			dropped,
		))
	}
	return report.Write(ctx, tx, opts, statuses, ins, status.Status[any]{
		Name:        names[0],
		Variant:     status.VariantWarning,
		Message:     "Imported with links by channel key",
		Description: strings.Join(parts, "\n\n"),
	})
}

// listKeyLinks returns intro with a line for each of links below it.
func listKeyLinks(intro string, links []KeyLink) string {
	var b strings.Builder
	b.WriteString(intro)
	for _, l := range links {
		fmt.Fprintf(&b, "\n- `%s`: key %d", l.File, l.Key)
		if l.Path != "" {
			fmt.Fprintf(&b, " is `%s`", l.Path)
		}
	}
	return b.String()
}
