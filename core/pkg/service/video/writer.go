// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package video

import (
	"context"
	"slices"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/handle"
)

// Writer is used to create, update, and delete video views within Synnax. The writer
// executes all operations within the transaction provided to the Service.NewWriter
// method.
type Writer struct {
	tx         gorp.Tx
	table      *gorp.Table[Key, *Video]
	named      group.NamedTable[Key, *Video]
	handled    group.HandledTable[Key, *Video]
	dispatcher actions.Dispatcher[Key, Action]
}

// WithDispatchKey returns a copy of the writer that stamps dispatchKey onto the
// broadcasts it emits, so the client that sent the write recognizes its own echo.
func (w Writer) WithDispatchKey(dispatchKey string) Writer {
	w.dispatcher = w.dispatcher.WithDispatchKey(dispatchKey)
	return w
}

// WithRenameIfTaken returns a copy of the writer. When rename is true, its creates give
// a free name, such as "Overview (1)", to a video whose name is taken.
func (w Writer) WithRenameIfTaken(rename bool) Writer {
	w.named.RenameIfTaken = rename
	return w
}

// Create creates the given video view, assigning a new key when v.Key is zero. The
// video view must belong to a project. A video view in a group belongs to the project
// that holds the group. Create returns an error wrapping validate.ErrValidation when a
// video view with v.Key exists, or another one has its name in its group or project.
func (w Writer) Create(ctx context.Context, v *Video) error {
	if v.Key == uuid.Nil() {
		v.Key = uuid.New()
	}
	return w.write(ctx, v, func(ctx context.Context, tx gorp.Tx) error {
		if err := w.handled.Take(ctx, tx, v, w.named.RenameIfTaken); err != nil {
			return err
		}
		return w.named.Create(ctx, tx, v)
	})
}

// replace gives v the key and the handle of the stored video view id and writes v in
// its place, by the rules of Create. It returns an error wrapping query.ErrNotFound
// when there is none.
func (w Writer) replace(ctx context.Context, id resource.ID, v *Video) (err error) {
	if v.Key, err = resource.ParseUUIDKey(id); err != nil {
		return err
	}
	return group.SiblingError(w.write(ctx, v, w.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Video](v.Key)).
		Change(func(_ gorp.Context, stored *Video) *Video {
			v.Handle = stored.Handle
			return v
		}).
		Exec))
}

// write fills in and checks v, then writes it through store.
func (w Writer) write(
	ctx context.Context,
	v *Video,
	store func(context.Context, gorp.Tx) error,
) error {
	if v.Group != nil {
		proj, err := project.GroupProject(ctx, w.tx, v.Group, resource.TypeVideo)
		if err != nil {
			return err
		}
		v.Project = proj
	}
	if err := v.Validate(); err != nil {
		return err
	}
	if err := project.CheckMember(v.Project); err != nil {
		return err
	}
	if err := store(ctx, w.tx); err != nil {
		return err
	}
	w.dispatcher.Attach(
		w.tx,
		v.Key,
		NewCreateAction(CreatePayload{Video: *v}),
	)
	return nil
}

// setProject moves the video views with keys that are not in the project p into p, and
// attaches a set project action for each one.
func (w Writer) setProject(ctx context.Context, p project.Key, keys ...Key) error {
	var moved []Key
	if err := w.table.NewUpdate().
		Where(gorp.And(
			gorp.MatchKeys[Key, *Video](keys...),
			gorp.Match(func(_ gorp.Context, e *Video) (bool, error) {
				return e.Project == nil || *e.Project != p, nil
			}),
		)).
		Change(func(_ gorp.Context, e *Video) *Video {
			moved = append(moved, e.Key)
			e.Project = &p
			return e
		}).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	for _, k := range moved {
		w.dispatcher.Attach(
			w.tx,
			k,
			NewSetAction(SetPayload{Path: []string{"project"}, Value: p}),
		)
	}
	return nil
}

// CreateMany creates the given video views. It returns an error wrapping
// validate.ErrValidation when a video view with one of their keys exists.
func (w Writer) CreateMany(ctx context.Context, videos *[]Video) error {
	for i := range *videos {
		if err := w.Create(ctx, &(*videos)[i]); err != nil {
			return err
		}
	}
	return nil
}

// Delete deletes the video views with the given keys.
func (w Writer) Delete(ctx context.Context, keys ...Key) error {
	return w.table.NewDelete().
		Where(gorp.MatchKeys[Key, *Video](keys...)).
		Exec(ctx, w.tx)
}

// Apply applies a sequence of actions to the video view with the given key and attaches
// them to the transaction of w, so its commit broadcasts them with the dispatch key of
// w. A move into a group also moves the video view into the project that holds the
// group, and a move into another project moves it out of its group. Apply attaches the
// actions of each such move after acts and returns them. It returns a validation error,
// and stores nothing, if the actions leave the video view invalid.
func (w Writer) Apply(ctx context.Context, key Key, acts ...Action) ([]Action, error) {
	var added []Action
	var followed handle.Handle
	if err := w.table.NewUpdate().Where(gorp.MatchKeys[Key, *Video](key)).
		ChangeErr(func(_ gorp.Context, prev *Video) (*Video, error) {
			next, err := Reduce(*prev, acts...)
			if err != nil {
				return nil, err
			}
			if followed, err = w.handled.Follow(ctx, w.tx, prev, &next); err != nil {
				return nil, err
			}
			var placed project.Placement
			if placed, added, err = project.Place(
				ctx,
				w.tx,
				resource.TypeVideo,
				project.Placement{Group: prev.Group, Project: prev.Project},
				project.Placement{Group: next.Group, Project: next.Project},
				newSetAction,
				newRemoveAction,
			); err != nil {
				return nil, err
			}
			next.Group, next.Project = placed.Group, placed.Project
			if err = next.Validate(); err != nil {
				return nil, err
			}
			return &next, project.CheckMember(next.Project)
		}).Exec(ctx, w.tx); err != nil {
		return nil, group.SiblingError(err)
	}
	group.AttachFollowed(w.dispatcher, w.tx, key, followed, NewSetAction)
	w.dispatcher.Attach(w.tx, key, slices.Concat(acts, added)...)
	return added, nil
}
