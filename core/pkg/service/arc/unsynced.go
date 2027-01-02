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
	"maps"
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
	// mu guards holds and last.
	mu sync.Mutex
	// holds has the holds of each Arc, so the end of one does not end a later one.
	holds map[Key]set.Set[uint64]
	last  uint64
}

// committed is the hold of each change that no open transaction made.
const committed uint64 = 0

func newUnsynced() *unsynced {
	return &unsynced{
		attachment: gorp.NewAttachment[Key](),
		holds:      make(map[Key]set.Set[uint64]),
	}
}

// add attaches key to tx and holds it. A tx that ends with no commit ends its hold.
func (u *unsynced) add(tx gorp.Tx, key Key) {
	u.attachment.Add(tx, key)
	u.mu.Lock()
	defer u.mu.Unlock()
	u.last++
	hold := u.last
	u.put(key, hold)
	gorp.AfterEnd(tx, func(done bool) {
		u.mu.Lock()
		defer u.mu.Unlock()
		u.end(key, hold)
		if done {
			u.put(key, committed)
		}
	})
}

// put adds hold to the holds of key. The caller holds mu.
func (u *unsynced) put(key Key, hold uint64) {
	if u.holds[key] == nil {
		u.holds[key] = set.New[uint64]()
	}
	u.holds[key].Add(hold)
}

// end removes hold from the holds of key. The caller holds mu.
func (u *unsynced) end(key Key, hold uint64) {
	holds := u.holds[key]
	holds.Remove(hold)
	if len(holds) == 0 {
		delete(u.holds, key)
	}
}

func (u *unsynced) hold(key Key) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.put(key, committed)
}

// release ends the hold of the changes to key that no open transaction made.
func (u *unsynced) release(key Key) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.end(key, committed)
}

func (u *unsynced) held() []Key {
	u.mu.Lock()
	defer u.mu.Unlock()
	return slices.Collect(maps.Keys(u.holds))
}

// unitUser is an Arc that uses channels whose units change.
type unitUser struct {
	arc Arc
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
		return unitUser{arc: a, channels: held.all(a.Base())}
	})
	named, err := s.unsyncedUsers(ctx, snap, keys)
	if err != nil {
		return nil, err
	}
	for _, n := range named {
		i := slices.IndexFunc(
			users,
			func(u unitUser) bool { return u.arc.Base().Key == n.arc.Base().Key },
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
	users, err := s.naming(ctx, snap, unlisted, keys)
	if err != nil {
		return nil, err
	}
	var modules []modulePath
	for _, u := range users {
		if u.arc.Type() != TypeModule {
			continue
		}
		path, err := s.pathOf(ctx, snap, u.arc)
		if err != nil {
			return nil, err
		}
		modules = append(
			modules, modulePath{project: u.arc.Base().Project, path: path},
		)
	}
	if len(modules) == 0 {
		return users, nil
	}
	importers, err := s.importersOf(ctx, snap, modules...)
	if err != nil {
		return nil, err
	}
	named, err := s.naming(ctx, snap, importers, keys)
	return append(users, named...), err
}

// naming returns each Arc of arcs whose source names a channel of keys, with those
// channels. It skips an Arc that snap does not hold.
func (s *Service) naming(
	ctx context.Context,
	snap gorp.Snapshot,
	arcs []Key,
	keys []channel.Key,
) ([]unitUser, error) {
	var found []Arc
	if err := gorp.BindValues(s.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Arc](arcs...)).
		SkipMissingKeys(), &found).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	var users []unitUser
	for _, a := range found {
		named, err := s.namedBy(ctx, snap, a, set.New[Key]())
		if err != nil {
			return nil, err
		}
		if named = lo.Intersect(named, keys); len(named) > 0 {
			users = append(users, unitUser{arc: a, channels: named})
		}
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
