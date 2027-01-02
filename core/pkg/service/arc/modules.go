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

	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/symbol"
	arctext "github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc/folder"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
)

// moduleSource returns a loader source that reads the text of the module at an
// import path, one folder below Arcs per segment. It sees only the modules that a
// program of the project reader sees and that every filter matches.
func (s *Service) moduleSource(
	snap gorp.Snapshot,
	reader *project.Key,
	channels unitChannels,
	filters ...Filter,
) func(context.Context, string) (arctext.Module, error) {
	return func(ctx context.Context, path string) (arctext.Module, error) {
		m, err := s.retrieveModuleText(ctx, snap, reader, path, filters...)
		if err != nil {
			return arctext.Module{}, err
		}
		return m.in(channels), nil
	}
}

// unitChannels returns the channels that a program sees, for a text whose record names
// units.
type unitChannels = func(units []channel.UnitUse) symbol.Resolver

// moduleText is what a compile reads of a module: its text, and the units that its
// record names.
type moduleText struct {
	text  arctext.Text
	units []channel.UnitUse
}

// in returns the module of m with its channels from channels.
func (m moduleText) in(channels unitChannels) arctext.Module {
	return arctext.Module{Text: m.text, Channels: channels(m.units)}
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
			folders []folder.Folder
			arcs    []Arc
		)
		if err := s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
			if err := s.folders.NewRetrieve().
				Entries(&folders).
				Exec(ctx, snap); err != nil {
				return err
			}
			return s.NewRetrieve().Entries(&arcs).Exec(ctx, snap)
		}); err != nil {
			return nil, err
		}
		byKey := make(map[folder.Key]folder.Folder, len(folders))
		for _, d := range folders {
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
			segments := []string{a.Base().Handle}
			for p := a.Base().Folder; p != nil && *p != s.root; p = byKey[*p].Parent {
				segments = append(segments, byKey[*p].Handle)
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
// in lookups. A read gives the same answer when it gives the same text and units, or
// the same error.
func (s *Service) checkedModuleSource(
	snap gorp.Snapshot,
	lookups *resolver.Lookups,
	reader *project.Key,
	channels unitChannels,
) func(context.Context, string) (arctext.Module, error) {
	read := resolver.CheckedRead(
		snap,
		lookups,
		func(ctx context.Context, snap gorp.Snapshot, path string) (moduleText, error) {
			return s.retrieveModuleText(ctx, snap, reader, path)
		},
		func(a, b moduleText) bool {
			return a.text.Raw == b.text.Raw && slices.Equal(a.units, b.units)
		},
	)
	return func(ctx context.Context, path string) (arctext.Module, error) {
		m, err := read(ctx, path)
		if err != nil {
			return arctext.Module{}, err
		}
		return m.in(channels), nil
	}
}

// importLoader returns a loader of the modules in tx that a program of the project
// reader sees, for the text of an imported file.
func (s *Service) importLoader(tx gorp.Tx, reader *project.Key) *arctext.Loader {
	channels := func(units []channel.UnitUse) symbol.Resolver {
		return readOnlyTimes{
			Resolver:     resolver.New(s.cfg.Channel, tx, reader, units...),
			calculations: s.cfg.Calculation,
			snap:         tx,
		}
	}
	return newLoader(
		s.moduleSource(tx, reader, channels), nil, NewStoredSymbols, true,
	)
}

// StoredModules returns a source of the text of each Core-wide module in tx, for a
// migration that runs before FillHandles. It reads each segment of a path as a name, as
// a v0.62 Core did.
func (s *Service) StoredModules(tx gorp.Tx) channelv1.ModuleSource {
	return func(ctx context.Context, path string) (string, error) {
		m, err := s.storedModuleText(ctx, tx, path)
		return m.text.Raw, err
	}
}

// storedModuleSource returns a loader source of the modules that StoredModules reads.
func (s *Service) storedModuleSource(
	tx gorp.Tx,
	channels unitChannels,
) func(context.Context, string) (arctext.Module, error) {
	return func(ctx context.Context, path string) (arctext.Module, error) {
		m, err := s.storedModuleText(ctx, tx, path)
		if err != nil {
			return arctext.Module{}, err
		}
		return m.in(channels), nil
	}
}

func (s *Service) storedModuleText(
	ctx context.Context,
	tx gorp.Tx,
	path string,
) (moduleText, error) {
	named := func(name string) Filter { return MatchNames(name) }
	a, err := s.retrieveAt(ctx, tx, nil, path, folder.MatchNames, named)
	if err != nil {
		return moduleText{}, err
	}
	return moduleTextOf(a, path)
}

func (s *Service) retrieveModuleText(
	ctx context.Context,
	snap gorp.Snapshot,
	reader *project.Key,
	path string,
	filters ...Filter,
) (moduleText, error) {
	a, err := s.retrieveArc(ctx, snap, reader, path, filters...)
	if err != nil {
		return moduleText{}, err
	}
	return moduleTextOf(a, path)
}

// moduleTextOf returns the text of a, the Arc at an import path, or an error when a is
// no module with a text.
func moduleTextOf(a Arc, path string) (moduleText, error) {
	if a.Type() != TypeModule {
		return moduleText{}, errors.Newf(
			"%q is an automation and cannot be imported", path,
		)
	}
	src, ok := a.Base().Source.Variant.(TextSource)
	if !ok {
		return moduleText{}, errors.Newf(
			"module %q is a graph and cannot be imported", path,
		)
	}
	return moduleText{text: src.Text.Materialize(), units: a.Base().Units}, nil
}

// retrieveArc returns the Arc of either type that a program of the project reader sees
// at an import path and that every filter matches. Directly below the root, two
// projects can hold one handle, and reader sees at most one entry of it.
func (s *Service) retrieveArc(
	ctx context.Context,
	snap gorp.Snapshot,
	reader *project.Key,
	path string,
	filters ...Filter,
) (Arc, error) {
	return s.retrieveAt(
		ctx, snap, reader, path, folder.MatchHandles,
		func(h string) Filter {
			return And(append([]Filter{MatchHandles(h)}, filters...)...)
		},
	)
}

// retrieveAt returns the Arc that reader sees at path. matchFolders and matchArcs match
// the folders and the Arcs that one segment of path names.
func (s *Service) retrieveAt(
	ctx context.Context,
	snap gorp.Snapshot,
	reader *project.Key,
	path string,
	matchFolders func(...string) folder.Filter,
	matchArcs func(string) Filter,
) (Arc, error) {
	notFound := errors.Wrapf(symbol.ErrModuleNotFound, "unknown module %q", path)
	segments := strings.Split(path, ".")
	parent := s.root
	for _, segment := range segments[:len(segments)-1] {
		var folders []folder.Folder
		if err := s.folders.NewRetrieve().
			Where(folder.And(
				folder.MatchParents(parent),
				matchFolders(segment),
			)).
			Entries(&folders).
			Exec(ctx, snap); err != nil {
			return Arc{}, err
		}
		d, ok := lo.Find(folders, func(d folder.Folder) bool {
			return sees(reader, d.Project)
		})
		if !ok {
			return Arc{}, notFound
		}
		parent = d.Key
	}
	var arcs []Arc
	if err := s.NewRetrieve().
		Where(And(MatchFolders(parent), matchArcs(segments[len(segments)-1]))).
		Entries(&arcs).
		Exec(ctx, snap); err != nil {
		return Arc{}, err
	}
	a, ok := lo.Find(arcs, func(a Arc) bool { return sees(reader, a.Base().Project) })
	if !ok {
		return Arc{}, notFound
	}
	return a, nil
}
