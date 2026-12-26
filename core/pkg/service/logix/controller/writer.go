// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package controller

import (
	"context"
	"strconv"
	"strings"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// validateController checks c against its schema. It also checks that each binding is
// keyed by its channel, and that a list binds each tag once. The controller ignores the
// case of a tag name, so two tags that differ only in case are one tag.
func validateController(c Controller) error {
	if err := c.Validate(); err != nil {
		return err
	}
	v := validate.New()
	tags := set.New[string]()
	for i, r := range c.Reads {
		checkBinding(v, tags, "reads."+strconv.Itoa(i), r.Key, r.Tag, r.Channel)
	}
	tags = set.New[string]()
	for i, w := range c.Writes {
		checkBinding(v, tags, "writes."+strconv.Itoa(i), w.Key, w.Tag, w.Channel)
	}
	return v.Error()
}

// checkBinding refuses a binding whose key is not its channel key, so that patch
// actions address each binding by its channel, and one whose tag is already in tags.
func checkBinding(
	v *validate.Validator,
	tags set.Set[string],
	path, key, tag string,
	ch channel.Key,
) {
	v.Ternary(path+".key", key != ch.String(), "must be the channel key")
	name := strings.ToLower(tag)
	v.Ternaryf(path+".tag", tags.Contains(name), "duplicates the binding of %s", tag)
	tags.Add(name)
}

// Writer creates, updates, and deletes Logix controllers in the transaction given to
// Service.NewWriter.
type Writer struct {
	tx         gorp.Tx
	status     status.Writer
	statuses   *status.Service
	table      *gorp.Table[Key, *Controller]
	dispatcher actions.Dispatcher[Key, Action]
}

// WithDispatchKey returns a copy of the writer that stamps dispatchKey onto the
// broadcasts it emits, so the client that sent the write recognizes its own echo.
func (w Writer) WithDispatchKey(dispatchKey string) Writer {
	w.dispatcher = w.dispatcher.WithDispatchKey(dispatchKey)
	return w
}

func (w Writer) setStatus(ctx context.Context, c Controller) error {
	var st Status
	err := w.statuses.NewRetrieve[StatusDetails]().
		Where(status.MatchOwners[StatusDetails](c.ResourceID())).
		Entry(&st).
		Exec(ctx, w.tx)
	if errors.Is(err, query.ErrNotFound) {
		st = status.Pending(c.ResourceID(), StatusDetails{Controller: c.Key})
	} else if err != nil {
		return err
	}
	st.Name = c.Name
	st.Details.Rack = c.Rack
	return w.status.Set(ctx, &st)
}

// Create stores c and writes a pending status when it has none. An existing status
// takes the name and rack of c. A controller with a nil key gets a new one. It returns
// a
// validation error when c is invalid or when its rack does not exist. After the
// transaction commits, Create broadcasts a create action that carries the stored
// controller.
func (w Writer) Create(ctx context.Context, c *Controller) error {
	if c.Key == uuid.Nil() {
		c.Key = uuid.New()
	}
	if err := validateController(*c); err != nil {
		return err
	}
	if err := w.checkGroup(ctx, *c); err != nil {
		return err
	}
	if err := w.table.NewCreate().Exclusive().Entry(c).Exec(ctx, w.tx); err != nil {
		return err
	}
	if err := w.setStatus(ctx, *c); err != nil {
		return err
	}
	w.dispatcher.Attach(w.tx, c.Key, NewCreateAction(CreatePayload{Controller: *c}))
	return nil
}

// Apply applies the actions to the controller stored under key and attaches them to the
// transaction of w, so its commit broadcasts them with the dispatch key of w. Each
// action edits only its path of the controller that the transaction reads, so edits to
// other paths that committed before it survive. An empty action list does nothing.
// Apply returns an error wrapping validate.ErrValidation when an action is a create or
// the result is invalid, and an error wrapping query.ErrNotFound when no controller is
// stored under key.
func (w Writer) Apply(ctx context.Context, key Key, acts ...Action) error {
	if len(acts) == 0 {
		return nil
	}
	if err := w.update(ctx, key, func(c Controller) (Controller, error) {
		return Reduce(c, acts...)
	}); err != nil {
		return err
	}
	w.dispatcher.Attach(w.tx, key, acts...)
	return nil
}

// update applies change to the controller stored under key. A rename or rack move
// updates
// the status, or writes a pending one when it is missing.
func (w Writer) update(
	ctx context.Context,
	key Key,
	change func(Controller) (Controller, error),
) error {
	var prev, next Controller
	var left bool
	if err := w.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Controller](key)).
		ChangeErr(func(_ gorp.Context, c *Controller) (*Controller, error) {
			prev = *c
			updated, err := change(*c)
			if err != nil {
				return nil, err
			}
			if group.KeptOnMove(
				c.Rack.ResourceID(),
				updated.Rack.ResourceID(),
				c.Group,
				updated.Group,
			) {
				updated.Group, left = nil, true
			}
			updated.Key = key
			if err := validateController(updated); err != nil {
				return nil, err
			}
			next = updated
			return &updated, nil
		}).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	if left {
		w.leaveGroup(key)
	}
	if err := w.checkGroup(ctx, next); err != nil {
		return err
	}
	if next.Name != prev.Name || next.Rack != prev.Rack {
		return w.setStatus(ctx, next)
	}
	return nil
}

// Delete removes the controllers stored under keys with their statuses. Delete is
// idempotent.
func (w Writer) Delete(ctx context.Context, keys ...Key) error {
	return w.table.NewDelete().
		Where(gorp.MatchKeys[Key, *Controller](keys...)).
		Exec(ctx, w.tx)
}

// leaveGroup broadcasts that the record with key left its group. It carries no
// dispatch key, so the client that moved the record applies it too.
func (w Writer) leaveGroup(key Key) {
	w.dispatcher.WithDispatchKey("").Attach(
		w.tx,
		key,
		NewSetAction(SetPayload{Path: []string{"group"}}),
	)
}

func (w Writer) checkGroup(ctx context.Context, c Controller) error {
	return group.CheckMember(
		ctx,
		w.tx,
		c.Group,
		resource.TypeLogixController,
		new(c.Rack.ResourceID()),
	)
}
