// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package group

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/patch"
)

// followedHandle returns the handle that a rename from prev to next gives a record with
// the handle h, or an empty one when h stays. A handle follows the name for as long as
// it is one that prev gives, in any case, or that handle with a number, as a create
// gives it when another record has the handle. The handle of a record with no name
// always follows. word is the handle of a name that gives none, or empty.
func followedHandle(h handle.Handle, prev, next, word string) handle.Handle {
	if h == "" || next == prev ||
		(prev != "" && !comesFrom(h, handle.From(prev, word))) {
		return ""
	}
	to := handle.From(next, "")
	if comesFrom(h, to) {
		return ""
	}
	return to
}

// comesFrom reports whether h is made, or made with a number after it, in any case.
func comesFrom(h, made handle.Handle) bool {
	h, made = handle.Fold(h), handle.Fold(made)
	if h == made {
		return true
	}
	i := strings.LastIndexByte(h, '_')
	if i < 0 {
		return false
	}
	n, err := strconv.Atoi(h[i+1:])
	return err == nil && n > 1 && h == handle.Numbered(made, n)
}

// Follow gives next, the changed form of the stored entry prev, the handle that its new
// name gives, as followedHandle does, and returns it. When another entry has that one,
// as seen by snap, next takes the first number that is free, as Take does. Follow
// returns an empty handle when the change sets a handle, or when the handle does not
// follow. It returns an error wrapping validate.ErrValidation when the change clears
// the handle or sets one that cannot name a file. The write of next fails when another
// entry has the handle that it sets.
func (t HandledTable[K, E]) Follow(
	ctx context.Context,
	snap gorp.Snapshot,
	prev, next E,
) (handle.Handle, error) {
	if err := t.checkChange(prev, next); err != nil {
		return "", err
	}
	from, _ := t.SiblingOf(prev)
	to, ok := t.SiblingOf(next)
	if !ok || to.Name != from.Name {
		return "", nil
	}
	h := followedHandle(from.Name, t.NameOf(prev), t.NameOf(next), string(t.Type))
	if h == "" {
		return "", nil
	}
	free, err := firstFree(to, func(s Sibling) (bool, error) {
		clashes, err := t.Index.Clashes(ctx, snap, s)
		return len(clashes) > 0, err
	}, numberedHandle(h))
	if err != nil {
		return "", err
	}
	t.SetHandle(next, free.Name)
	return free.Name, nil
}

// Follow returns the stored group prev after an apply of acts, with the handle that
// Writer.Apply stores for it, as seen by snap. It returns the errors of Writer.Apply
// for the handle.
func (s *Service) Follow(
	ctx context.Context,
	snap gorp.Snapshot,
	prev Group,
	acts ...Action,
) (Group, error) {
	next, _, err := followGroup(ctx, snap, s.handled(prev.Scope), prev, acts)
	return next, err
}

// followGroup returns prev after an apply of acts, and the handle that its new name
// gave it, as HandledTable.Follow does. A handle that acts set stays, also when it is
// the one that prev has.
func followGroup(
	ctx context.Context,
	snap gorp.Snapshot,
	t HandledTable[Key, *Group],
	prev Group,
	acts []Action,
) (Group, handle.Handle, error) {
	next, err := Reduce(prev, acts...)
	if err != nil {
		return Group{}, "", err
	}
	if slices.ContainsFunc(acts, func(a Action) bool {
		return a.Set != nil && slices.Equal(a.Set.Path, []string{"handle"})
	}) {
		err = t.checkChange(&prev, &next)
		return next, "", err
	}
	h, err := t.Follow(ctx, snap, &prev, &next)
	return next, h, err
}

// setPayload is the payload of the set action of a record type. Its tags are those of
// the generated types, which differ from the aligned form that the linter wants of
// fields on adjacent lines.
type setPayload interface {
	~struct {
		Path []string `json:"path" msgpack:"path"`

		Value any `json:"value" msgpack:"value"`

		Guards []patch.Guard `json:"guards" msgpack:"guards"`
	}
}

// AttachFollowed attaches the handle h, which the rename of the record with key gave
// it, to tx. The broadcast carries no dispatch key, so the client that sent the rename
// applies it too. d is the dispatcher of the rename, and set makes an action of the
// record type. An empty h attaches nothing.
func AttachFollowed[K comparable, A any, P setPayload](
	d actions.Dispatcher[K, A],
	tx gorp.Tx,
	key K,
	h handle.Handle,
	set func(P) A,
) {
	if h != "" {
		d.WithDispatchKey("").
			Attach(tx, key, set(P{Path: []string{"handle"}, Value: h}))
	}
}
