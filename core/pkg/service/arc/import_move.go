// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc

import (
	"context"
	"strings"

	arctext "github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

// importMove is a change of the import path of a module, or of every module below a
// folder.
type importMove struct {
	from, to modulePath
	folder   bool
}

// importMoveOf returns the move of the module or the folder prev to next. The folders
// that hold either one are as the transaction of w has them.
func (w Writer) importMoveOf(
	ctx context.Context,
	prev, next entry,
) (importMove, error) {
	from, err := entryPath(ctx, w.tx, w.folders, w.root, prev)
	if err != nil {
		return importMove{}, err
	}
	to, err := entryPath(ctx, w.tx, w.folders, w.root, next)
	if err != nil {
		return importMove{}, err
	}
	return importMove{
		from:   modulePath{project: prev.project, path: from},
		to:     modulePath{project: next.project, path: to},
		folder: next.id.Type == resource.TypeArcFolder,
	}, nil
}

// pathOf returns the new path of the module that had the import path path, and false
// for a module that does not move.
func (m importMove) pathOf(path string) (string, bool) {
	if !m.folder {
		return m.to.path, path == m.from.path
	}
	below, ok := strings.CutPrefix(path, m.from.path+".")
	return m.to.path + "." + below, ok
}

// importersOf returns the key of each text-mode Arc that saw the old place of m and
// imports a path that m changes.
func (w Writer) importersOf(ctx context.Context, m importMove) ([]Key, error) {
	if m.from.path == m.to.path {
		return nil, nil
	}
	var arcs []Arc
	if err := gorp.BindValues(w.table.NewRetrieve(), &arcs).
		Exec(ctx, w.tx); err != nil {
		return nil, err
	}
	var importers []Key
	for _, a := range arcs {
		b := a.Base()
		src, ok := b.Source.Variant.(TextSource)
		if !ok || !sees(b.Project, m.from.project) {
			continue
		}
		raw := src.Text.Materialize().Raw
		if len(arctext.MoveImports(raw, m.pathOf)) > 0 {
			importers = append(importers, b.Key)
		}
	}
	return importers, nil
}

// followImports gives each import of a module that m moves its new path, in the text of
// each Arc in keys. It leaves an Arc that does not see the new place of m, whose
// compile then names the path that it misses.
func (w Writer) followImports(ctx context.Context, m importMove, keys []Key) error {
	for _, key := range keys {
		t, ok, err := readText(ctx, w.tx, w.table, key)
		if err != nil {
			return err
		}
		if !ok || !sees(t.Project, m.to.project) {
			continue
		}
		if err := w.EditText(
			ctx, key, arctext.MoveImports(t.Source, m.pathOf),
		); err != nil {
			return err
		}
	}
	return nil
}
