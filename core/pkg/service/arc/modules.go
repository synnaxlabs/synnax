// Copyright 2026 Synnax Labs, Inc.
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

	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/symbol"
	arctext "github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc/directory"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
)

// moduleSource returns a loader source that reads the text of the module at an
// import path, one directory below Arcs per segment. It sees only the modules that a
// program of the project reader sees and that every filter matches.
func (s *Service) moduleSource(
	snap gorp.Snapshot,
	reader *project.Key,
	filters ...Filter,
) func(context.Context, string) (arctext.Text, error) {
	return func(ctx context.Context, path string) (arctext.Text, error) {
		return s.retrieveModuleText(ctx, snap, reader, path, filters...)
	}
}

// modulePaths returns a loader function that lists the import path of each text
// module that a program of the project reader sees and that readable allows. It reads
// readable outside the snapshot, since reading the access can open a snapshot of its
// own.
func (s *Service) modulePaths(
	reader *project.Key,
	readable func(context.Context, resource.ID) (bool, error),
) func(context.Context) ([]string, error) {
	return func(ctx context.Context) ([]string, error) {
		var (
			dirs []directory.Directory
			arcs []Arc
		)
		if err := s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
			if err := s.directories.NewRetrieve().
				Entries(&dirs).
				Exec(ctx, snap); err != nil {
				return err
			}
			return s.NewRetrieve().Entries(&arcs).Exec(ctx, snap)
		}); err != nil {
			return nil, err
		}
		byKey := make(map[directory.Key]directory.Directory, len(dirs))
		for _, d := range dirs {
			byKey[d.Key] = d
		}
		paths := make([]string, 0, len(arcs))
		for _, a := range arcs {
			if _, ok := a.Base().Source.Variant.(TextSource); !ok ||
				a.Type() != TypeModule || !sees(reader, a.Base().Project) {
				continue
			}
			ok, err := readable(ctx, a.ResourceID())
			if err != nil {
				return nil, err
			}
			if !ok {
				continue
			}
			segments := []string{a.Base().Name}
			for p := a.Base().Directory; p != nil && *p != s.root; p = byKey[*p].Parent {
				segments = append(segments, byKey[*p].Name)
			}
			slices.Reverse(segments)
			paths = append(paths, strings.Join(segments, "."))
		}
		return paths, nil
	}
}

// Imported returns the key of each module that the Arcs with keys import in snap,
// directly or through another module, each once. It leaves out an import path at which
// the Arc sees no module. It returns query.ErrNotFound when no Arc has one of keys.
func (s *Service) Imported(
	ctx context.Context,
	snap gorp.Snapshot,
	keys ...Key,
) ([]Key, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	var arcs []Arc
	if err := s.NewRetrieve().
		Where(MatchKeys(keys...)).
		Entries(&arcs).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	var found []Key
	for _, a := range arcs {
		reader := a.Base().Project
		seen := set.New[Key]()
		for queue := []Arc{a}; len(queue) > 0; queue = queue[1:] {
			for _, path := range s.importsOf(queue[0]) {
				m, err := s.retrieveArc(ctx, snap, reader, path)
				if errors.Is(err, symbol.ErrModuleNotFound) {
					continue
				}
				if err != nil {
					return nil, err
				}
				if key := m.Base().Key; m.Type() == TypeModule && !seen.Contains(key) {
					seen.Add(key)
					found = append(found, key)
					queue = append(queue, m)
				}
			}
		}
	}
	return lo.Uniq(found), nil
}

// checkedModuleSource returns a loader source like moduleSource that records each read
// in lookups. A read gives the same answer when it gives the same text or error.
func (s *Service) checkedModuleSource(
	snap gorp.Snapshot,
	lookups *resolver.Lookups,
	reader *project.Key,
) func(context.Context, string) (arctext.Text, error) {
	return resolver.CheckedRead(
		snap,
		lookups,
		func(ctx context.Context, snap gorp.Snapshot, path string) (arctext.Text, error) {
			return s.retrieveModuleText(ctx, snap, reader, path)
		},
		func(a, b arctext.Text) bool { return a.Raw == b.Raw },
	)
}

func (s *Service) retrieveModuleText(
	ctx context.Context,
	snap gorp.Snapshot,
	reader *project.Key,
	path string,
	filters ...Filter,
) (arctext.Text, error) {
	a, err := s.retrieveModule(ctx, snap, reader, path, filters...)
	if err != nil {
		return arctext.Text{}, err
	}
	src, ok := a.Base().Source.Variant.(TextSource)
	if !ok {
		return arctext.Text{}, errors.Newf(
			"module %q is a graph and cannot be imported", path,
		)
	}
	return src.Text.Materialize(), nil
}

// retrieveModule returns the module that a program of the project reader sees at an
// import path and that every filter matches.
func (s *Service) retrieveModule(
	ctx context.Context,
	snap gorp.Snapshot,
	reader *project.Key,
	path string,
	filters ...Filter,
) (Arc, error) {
	a, err := s.retrieveArc(ctx, snap, reader, path, filters...)
	if err != nil {
		return Arc{}, err
	}
	if a.Type() != TypeModule {
		return Arc{}, errors.Newf("%q is an automation and cannot be imported", path)
	}
	return a, nil
}

// retrieveArc returns the Arc of either type that a program of the project reader sees
// at an import path and that every filter matches. Directly below the root, two
// projects can hold one name, and reader sees at most one entry of it.
func (s *Service) retrieveArc(
	ctx context.Context,
	snap gorp.Snapshot,
	reader *project.Key,
	path string,
	filters ...Filter,
) (Arc, error) {
	notFound := errors.Wrapf(symbol.ErrModuleNotFound, "unknown module %q", path)
	segments := strings.Split(path, ".")
	parent := s.root
	for _, name := range segments[:len(segments)-1] {
		var dirs []directory.Directory
		if err := s.directories.NewRetrieve().
			Where(directory.And(
				directory.MatchParents(parent),
				directory.MatchNames(name),
			)).
			Entries(&dirs).
			Exec(ctx, snap); err != nil {
			return Arc{}, err
		}
		d, ok := lo.Find(dirs, func(d directory.Directory) bool {
			return sees(reader, d.Project)
		})
		if !ok {
			return Arc{}, notFound
		}
		parent = d.Key
	}
	var arcs []Arc
	q := s.NewRetrieve().Where(And(
		MatchDirectories(parent),
		MatchNames(segments[len(segments)-1]),
	))
	for _, f := range filters {
		q = q.Where(f)
	}
	if err := q.Entries(&arcs).Exec(ctx, snap); err != nil {
		return Arc{}, err
	}
	a, ok := lo.Find(arcs, func(a Arc) bool { return sees(reader, a.Base().Project) })
	if !ok {
		return Arc{}, notFound
	}
	return a, nil
}
