// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package slave

import (
	"context"
	"fmt"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// Writer creates, updates, and deletes EtherCAT slaves in the transaction given to
// Service.NewWriter.
type Writer struct {
	tx         gorp.Tx
	status     status.Writer
	statuses   *status.Service
	table      *gorp.Table[Key, *Slave]
	named      group.NamedTable[Key, *Slave]
	dispatcher actions.Dispatcher[Key, Action]
}

// WithDispatchKey returns a copy of the writer that stamps dispatchKey onto the
// broadcasts it emits, so the client that sent the write recognizes its own echo.
func (w Writer) WithDispatchKey(dispatchKey string) Writer {
	w.dispatcher = w.dispatcher.WithDispatchKey(dispatchKey)
	return w
}

// WithRenameIfTaken returns a copy of the writer. When rename is true, its creates give
// a free name, such as "PLC (1)", to a slave whose name is taken.
func (w Writer) WithRenameIfTaken(rename bool) Writer {
	w.named.RenameIfTaken = rename
	return w
}

func (w Writer) setStatus(ctx context.Context, sl Slave) error {
	var s Status
	err := w.statuses.NewRetrieve[StatusDetails]().
		Where(status.MatchOwners[StatusDetails](sl.ResourceID())).
		Entry(&s).
		Exec(ctx, w.tx)
	if errors.Is(err, query.ErrNotFound) {
		s = status.Pending(sl.ResourceID(), StatusDetails{Slave: sl.Key})
	} else if err != nil {
		return err
	}
	s.Name = sl.Name
	s.Details.Rack = sl.Rack
	return w.status.Set(ctx, &s)
}

type address struct {
	index    uint16
	subIndex uint8
}

type readKind struct {
	address
	samples Samples
}

func bindingErr(field string, i int, b address, problem string) error {
	return errors.Wrapf(
		validate.ErrValidation,
		"%s.%d: entry 0x%04X:%02X %s",
		field,
		i,
		b.index,
		b.subIndex,
		problem,
	)
}

// binding names the binding that holds a read or state channel.
type binding struct {
	address
	field string
	i     int
}

// holders records which binding holds each read and state channel of a slave.
type holders map[channel.Key]binding

// claim records that b holds key. It returns a validation error when another binding
// holds key already. A zero key holds nothing.
func (h holders) claim(key channel.Key, b binding) error {
	if key == 0 {
		return nil
	}
	if prev, ok := h[key]; ok {
		return bindingErr(b.field, b.i, b.address, fmt.Sprintf(
			"holds the channel of %s.%d (entry 0x%04X:%02X)",
			prev.field,
			prev.i,
			prev.index,
			prev.subIndex,
		))
	}
	h[key] = b
	return nil
}

// validateSlave checks s, checks that each binding addresses one entry of the slave's
// PDOs, once, and checks that no two bindings hold the same read or state channel. Two
// outputs may share a command channel.
func validateSlave(s Slave) error {
	if err := s.Validate(); err != nil {
		return err
	}
	inputs := make(set.Set[address], len(s.PDOs.Inputs))
	for _, e := range s.PDOs.Inputs {
		inputs.Add(address{index: e.Index, subIndex: e.SubIndex})
	}
	reads := make(set.Set[readKind], len(s.ReadBindings))
	held := make(holders, len(s.ReadBindings)+len(s.WriteBindings))
	for i, b := range s.ReadBindings {
		a := address{index: b.Index, subIndex: b.SubIndex}
		if !inputs.Contains(a) {
			return bindingErr("read_bindings", i, a, "is not an input of the slave")
		}
		k := readKind{address: a, samples: b.Samples}
		if reads.Contains(k) {
			return bindingErr("read_bindings", i, a, "is bound twice")
		}
		reads.Add(k)
		bound := binding{address: a, field: "read_bindings", i: i}
		if err := held.claim(b.Channel, bound); err != nil {
			return err
		}
	}
	outputs := make(set.Set[address], len(s.PDOs.Outputs))
	for _, e := range s.PDOs.Outputs {
		outputs.Add(address{index: e.Index, subIndex: e.SubIndex})
	}
	writes := make(set.Set[address], len(s.WriteBindings))
	for i, b := range s.WriteBindings {
		a := address{index: b.Index, subIndex: b.SubIndex}
		if !outputs.Contains(a) {
			return bindingErr("write_bindings", i, a, "is not an output of the slave")
		}
		if writes.Contains(a) {
			return bindingErr("write_bindings", i, a, "is bound twice")
		}
		writes.Add(a)
		if b.State != nil {
			bound := binding{address: a, field: "write_bindings", i: i}
			if err := held.claim(*b.State, bound); err != nil {
				return err
			}
		}
	}
	return nil
}

// Create stores s and writes a pending status when it has none. An existing status
// takes the name and rack of s. A slave with a nil key gets a new one, and a slave
// takes the project of its master, if any. It returns a validation error when s is
// invalid, its name is taken, a binding does not address one entry of its PDOs, two
// bindings hold one read or state channel, its rack or master does not exist, it is in
// another project than its master, or a slave with its key exists. After the
// transaction commits, Create broadcasts a create action that carries the stored slave.
func (w Writer) Create(ctx context.Context, s *Slave) error {
	if s.Key == uuid.Nil() {
		s.Key = uuid.New()
	}
	if err := validateSlave(*s); err != nil {
		return err
	}
	var err error
	if s.Project, err = w.follow(ctx, *s, nil); err != nil {
		return err
	}
	if err := w.named.Create(ctx, w.tx, s); err != nil {
		return err
	}
	if err := w.setStatus(ctx, *s); err != nil {
		return err
	}
	w.dispatcher.Attach(w.tx, s.Key, NewCreateAction(CreatePayload{Slave: *s}))
	return nil
}

// Apply applies the actions to the slave stored under key and attaches them to the
// transaction of w, so its commit broadcasts them with the dispatch key of w. Each
// action edits only its path, so concurrent edits to different fields both survive. A
// slave that moves to another master takes the project of that master, if any. Apply
// returns an error wrapping validate.ErrValidation when an action is a create, the
// result is invalid or has a taken name, a binding does not address one entry of its
// PDOs, two bindings hold one read or state channel, or the slave leaves the project of
// its master. It returns an error wrapping query.ErrNotFound when no slave is stored
// under key.
func (w Writer) Apply(ctx context.Context, key Key, acts ...Action) error {
	followed, err := w.update(ctx, key, func(s Slave) (Slave, error) {
		return Reduce(s, acts...)
	})
	if err != nil {
		return err
	}
	w.dispatcher.Attach(w.tx, key, acts...)
	if followed != nil {
		// With no dispatch key, the client that sent the actions applies it too.
		w.dispatcher.WithDispatchKey("").
			Attach(w.tx, key, newSetProjectAction(*followed))
	}
	return nil
}

func newSetProjectAction(proj project.Key) Action {
	return NewSetAction(SetPayload{Path: []string{"project"}, Value: proj})
}

// follow returns the project of s, whose stored project is prev: the project of its
// master, or its own when the master is Core-wide.
func (w Writer) follow(
	ctx context.Context,
	s Slave,
	prev *project.Key,
) (*project.Key, error) {
	return project.Follow(ctx, w.tx, master.ResourceID(s.Master), prev, s.Project)
}

// update applies change to the slave stored under key and writes the status on a rename
// or rack move. When the slave takes the project of its master and change did not set
// it, update returns that project.
func (w Writer) update(
	ctx context.Context,
	key Key,
	change func(Slave) (Slave, error),
) (*project.Key, error) {
	var (
		prev, next Slave
		followed   *project.Key
	)
	if err := w.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Slave](key)).
		ChangeErr(func(_ gorp.Context, s *Slave) (*Slave, error) {
			prev = *s
			updated, err := change(*s)
			if err != nil {
				return nil, err
			}
			proj, err := w.follow(ctx, updated, s.Project)
			if err != nil {
				return nil, err
			}
			if lo.FromPtr(proj) != lo.FromPtr(updated.Project) {
				updated.Project, followed = proj, proj
			}
			updated.Key = key
			if err := validateSlave(updated); err != nil {
				return nil, err
			}
			next = updated
			return &updated, nil
		}).
		Exec(ctx, w.tx); err != nil {
		return nil, group.SiblingError(err)
	}
	if next.Name != prev.Name || next.Rack != prev.Rack {
		if err := w.setStatus(ctx, next); err != nil {
			return nil, err
		}
	}
	return followed, nil
}

// replace stores s, read from a file, over the slave that id names, and fills s with
// the stored slave. After the transaction commits, replace broadcasts a create action
// that carries it.
func (w Writer) replace(ctx context.Context, id resource.ID, s *Slave) error {
	key, err := resource.ParseUUIDKey(id)
	if err != nil {
		return err
	}
	if _, err = w.update(ctx, key, func(Slave) (Slave, error) {
		return *s, nil
	}); err != nil {
		return err
	}
	if err = gorp.BindValue(w.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Slave](key)), s).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	w.dispatcher.Attach(w.tx, key, NewCreateAction(CreatePayload{Slave: *s}))
	return nil
}

// Delete removes the slaves stored under keys with their statuses. Each master keeps
// the keys in its bus order until the next scan rewrites it. Delete is idempotent.
func (w Writer) Delete(ctx context.Context, keys ...Key) error {
	return w.table.NewDelete().
		Where(gorp.MatchKeys[Key, *Slave](keys...)).
		Exec(ctx, w.tx)
}
