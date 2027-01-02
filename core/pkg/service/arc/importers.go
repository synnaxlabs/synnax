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
	"slices"
	"strings"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/parser"
	arctext "github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc/folder"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"go.uber.org/zap"
)

// pathOf returns the import path of a in snap: the handles of its folders below
// Arcs, then its own handle.
func (s *Service) pathOf(
	ctx context.Context,
	snap gorp.Snapshot,
	a Arc,
) (string, error) {
	return entryPath(ctx, snap, s.folders, s.root, arcEntry(a))
}

// entryPath returns the handles of the folders of e below the folder root in snap, then
// the handle of e, joined by dots.
func entryPath(
	ctx context.Context,
	snap gorp.Snapshot,
	folders *folder.Table,
	root folder.Key,
	e entry,
) (string, error) {
	segments := []string{e.handle}
	parent := e.parent
	for {
		if parent == nil {
			return "", errors.Newf("%s is not below Arcs", e.id)
		}
		if *parent == root {
			break
		}
		var d folder.Folder
		if err := folders.NewRetrieve().
			Where(folder.MatchKeys(*parent)).
			Entry(&d).
			Exec(ctx, snap); err != nil {
			return "", err
		}
		segments = append(segments, d.Handle)
		parent = d.Parent
	}
	slices.Reverse(segments)
	return strings.Join(segments, "."), nil
}

// importsOf returns the import paths of a. A graph Arc has none. It reads tokens only,
// so a text that does not parse has imports too.
func (s *Service) importsOf(a Arc) []string {
	src, ok := a.Base().Source.Variant.(TextSource)
	if !ok {
		return nil
	}
	raw := withDocument(src).Text.Materialize().Raw
	if !strings.Contains(raw, parser.LiteralIMPORT) {
		return nil
	}
	lexer := parser.NewLexer(raw, parser.Config{})
	lexer.RemoveErrorListeners()
	var (
		tokens = lexer.GetAllTokens()
		names  = arctext.ImportNames(tokens)
		paths  []string
		prev   int
	)
	for i, t := range tokens {
		if t.GetChannel() != antlr.TokenDefaultChannel {
			continue
		}
		if names.Contains(i) {
			switch {
			case prev == parser.ArcLexerAS:
			case prev == parser.ArcLexerDOT && len(paths) > 0:
				paths[len(paths)-1] += "." + t.GetText()
			default:
				paths = append(paths, t.GetText())
			}
		}
		prev = t.GetTokenType()
	}
	return paths
}

// modulePath is the import path of a module and the project that holds the module, nil
// for a Core-wide one. Two projects can each hold a module at one path.
type modulePath struct {
	project *project.Key
	path    string
}

// importersOf returns the key of every Arc in snap that imports a module of modules,
// directly or through another module, each once. An Arc that does not see a module
// imports another one, or none, by the same path.
func (s *Service) importersOf(
	ctx context.Context,
	snap gorp.Snapshot,
	modules ...modulePath,
) ([]Key, error) {
	var arcs []Arc
	if err := gorp.BindValues(s.table.NewRetrieve(), &arcs).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	byPath := make(map[string][]Arc)
	for _, a := range arcs {
		for _, p := range s.importsOf(a) {
			byPath[p] = append(byPath[p], a)
		}
	}
	var (
		found []Key
		seen  = set.New[Key]()
		queue = slices.Clone(modules)
	)
	for len(queue) > 0 {
		next := queue[0]
		queue = queue[1:]
		for _, a := range byPath[next.path] {
			key := a.Base().Key
			if seen.Contains(key) || !sees(a.Base().Project, next.project) {
				continue
			}
			seen.Add(key)
			found = append(found, key)
			if a.Type() != TypeModule {
				continue
			}
			path, err := s.pathOf(ctx, snap, a)
			if err != nil {
				return nil, err
			}
			queue = append(queue, modulePath{project: a.Base().Project, path: path})
		}
	}
	return found, nil
}

// resyncImporting schedules a resync of every Arc with an import, since a path change
// may resolve or break any of them. It runs on the path-sync debouncer and reads
// committed state with no lock.
func (s *Service) resyncImporting(ctx context.Context, _ struct{}) {
	var arcs []Arc
	if err := gorp.BindValues(s.table.NewRetrieve(), &arcs).
		Exec(ctx, s.cfg.DB); err != nil {
		if failed(err) {
			s.cfg.L.Error("failed to resync importing arcs", zap.Error(err))
		}
		return
	}
	for _, a := range arcs {
		if len(s.importsOf(a)) > 0 {
			s.schedule(syncKey{arc: a.Base().Key})
		}
	}
}
