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
	"sync"

	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	arctext "github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
)

// unsynced attaches the Arcs that a transaction changes to it, for followCommit. It
// also holds each of them until a resync has done the work that the change needs.
type unsynced struct {
	attachment *gorp.Attachment[Key]
	// mu guards keys.
	mu   sync.Mutex
	keys set.Set[Key]
}

func newUnsynced() *unsynced {
	return &unsynced{
		attachment: gorp.NewAttachment[Key](),
		keys:       set.New[Key](),
	}
}

// add attaches key to tx and holds it. A rollback does not release it, which costs a
// later lookup time and changes no result.
func (u *unsynced) add(tx gorp.Tx, key Key) {
	u.hold(key)
	u.attachment.Add(tx, key)
}

func (u *unsynced) hold(key Key) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.keys.Add(key)
}

func (u *unsynced) release(key Key) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.keys.Remove(key)
}

func (u *unsynced) held() []Key {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.keys.Slice()
}

// unitUser is an Arc that uses channels whose units change.
type unitUser struct {
	base Base
	// channels are channels that the Arc uses.
	channels []channel.Key
}

// unitUsers returns the Arcs that use a channel of keys. The lists of an Arc that is
// not synced can miss a channel, so unitUsers reads the source of each such Arc. The
// Arc may not compile, so that read takes each name that can be a channel.
func (s *Service) unitUsers(
	ctx context.Context,
	snap gorp.Snapshot,
	keys ...channel.Key,
) ([]unitUser, error) {
	listed, err := s.users(ctx, snap, keys...)
	if err != nil {
		return nil, err
	}
	held := heldChannels{params: s.params}
	users := lo.Map(listed, func(a Arc, _ int) unitUser {
		return unitUser{base: a.Base(), channels: held.all(a.Base())}
	})
	named, err := s.unsyncedUsers(ctx, snap, keys)
	if err != nil {
		return nil, err
	}
	for _, n := range named {
		i := slices.IndexFunc(
			users,
			func(u unitUser) bool { return u.base.Key == n.base.Key },
		)
		if i < 0 {
			users = append(users, n)
			continue
		}
		users[i].channels = append(users[i].channels, n.channels...)
	}
	return users, nil
}

// unsyncedUsers returns the Arcs that are not synced and whose source names a channel
// of keys, and the importers of each such module, since a module can give a channel a
// name that they use. An Arc can be in the result more than once.
func (s *Service) unsyncedUsers(
	ctx context.Context,
	snap gorp.Snapshot,
	keys []channel.Key,
) ([]unitUser, error) {
	unlisted := lo.Union(s.resyncs.held(), s.editedModules.held())
	if len(unlisted) == 0 {
		return nil, nil
	}
	arcs, err := s.retrieveExisting(ctx, snap, unlisted)
	if err != nil {
		return nil, err
	}
	var (
		users    []unitUser
		modules  []modulePath
		exported []channel.Key
	)
	for _, a := range arcs {
		named, err := s.namedBy(ctx, snap, a, set.New[Key]())
		if err != nil {
			return nil, err
		}
		if named = lo.Intersect(named, keys); len(named) == 0 {
			continue
		}
		users = append(users, unitUser{base: a.Base(), channels: named})
		if a.Type() != TypeModule {
			continue
		}
		path, err := s.pathOf(ctx, snap, a)
		if err != nil {
			return nil, err
		}
		modules = append(modules, modulePath{project: a.Base().Project, path: path})
		exported = append(exported, named...)
	}
	if len(modules) == 0 {
		return users, nil
	}
	importers, err := s.importersOf(ctx, snap, modules...)
	if err != nil {
		return nil, err
	}
	if arcs, err = s.retrieveExisting(ctx, snap, importers); err != nil {
		return nil, err
	}
	for _, a := range arcs {
		users = append(users, unitUser{base: a.Base(), channels: exported})
	}
	return users, nil
}

// namedBy returns the channels that the names in the source of a can be, and those of
// each module that it imports, at any depth. It skips the Arcs of seen, and adds to it
// each one that it reads.
func (s *Service) namedBy(
	ctx context.Context,
	snap gorp.Snapshot,
	a Arc,
	seen set.Set[Key],
) ([]channel.Key, error) {
	b := a.Base()
	if seen.Contains(b.Key) {
		return nil, nil
	}
	seen.Add(b.Key)
	var (
		keys     []channel.Key
		channels = resolver.NewConsistent(
			resolver.New(s.cfg.Channel, snap, b.Project),
		)
	)
	for _, src := range Texts(a.Type(), b.Source) {
		for _, ref := range arctext.References(src.Text, parser.Config{}) {
			sym, err := channels.Resolve(ctx, ref.Name.String())
			if errors.Is(err, query.ErrNotFound) {
				continue
			}
			if err != nil {
				return nil, err
			}
			keys = append(keys, channel.Key(sym.ID))
		}
	}
	for _, path := range s.importsOf(a) {
		module, err := s.retrieveArc(ctx, snap, b.Project, path)
		if errors.Is(err, symbol.ErrModuleNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		named, err := s.namedBy(ctx, snap, module, seen)
		if err != nil {
			return nil, err
		}
		keys = append(keys, named...)
	}
	return keys, nil
}

// retrieveExisting returns the Arcs of keys that snap holds.
func (s *Service) retrieveExisting(
	ctx context.Context,
	snap gorp.Snapshot,
	keys []Key,
) ([]Arc, error) {
	var arcs []Arc
	err := gorp.BindValues(s.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Arc](keys...)).
		SkipMissingKeys(), &arcs).
		Exec(ctx, snap)
	return arcs, err
}
