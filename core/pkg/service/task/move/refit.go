// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package move

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// Refit says how the tasks of a device change when it gets the ports of another model.
type Refit struct {
	// Device is the device that the tasks use.
	Device resource.ID
	// Replacement is the device whose ports Device gets. It has the type of Device.
	Replacement resource.ID
	// Changes give channels of Device another address.
	Changes []Change
	// Disable are the channels to switch off when they do not fit.
	Disable channel.Keys
	// DryRun switches off each channel that does not fit, instead of returning an error
	// for the ones that neither Changes nor Disable names.
	DryRun bool
}

// Unfit is a config entry that cannot stay at its address.
type Unfit struct {
	// Channels are the channels of the entry.
	Channels channel.Keys `json:"channels"`
	// Address is where the entry was.
	Address string `json:"address"`
	// Task is the task of the entry.
	Task task.Key `json:"task"`
	// Reason says why the entry does not fit.
	Reason string `json:"reason"`
	// NoAddress is whether no other address of the device can take the entry.
	NoAddress bool `json:"no_address"`
}

// Refitted is what Writer.Refit changed.
type Refitted struct {
	Result
	// Unfit holds the entries that cannot stay at their address, with the ones that
	// Refit.Changes moved.
	Unfit []Unfit `json:"unfit"`
}

// judged is an enabled entry of the device that a Refit replaces.
type judged struct {
	*entry
	// exclusive is whether no other entry can use its address, as for an output.
	exclusive bool
	// unfit is why the entry cannot stay at its address, or nil when it can.
	unfit *Unfit
	// confirm is whether the entry can stay once a person picks its address again.
	confirm bool
}

// same returns whether e is the entry that j judges.
func (j *judged) same(e *entry) bool { return e.task == j.task && e.key == j.key }

// Refit changes the enabled entries of the tasks that use r.Device to fit the ports of
// r.Replacement. An entry that fits keeps its address, and so does one with no channel
// yet. It writes no device, so call it before r.Device gets the ports.
//
// Refit returns the validation errors of Apply for r.Changes, and one that names each
// channel that does not fit when r names neither an address for it nor to switch it
// off.
func (w Writer) Refit(ctx context.Context, r Refit) (Refitted, error) {
	m := &mover{
		Writer: w, snap: w.tx, replaced: r.Device, replacement: r.Replacement,
	}
	users, err := m.sortedUsers(ctx, r.Device)
	if err != nil {
		return Refitted{}, err
	}
	all, err := m.judge(ctx, users)
	if err != nil {
		return Refitted{}, err
	}
	changed, err := m.resolve(ctx, lo.Map(r.Changes, func(c Change, _ int) Change {
		c.FromDevice = r.Device.Key
		return c
	}))
	if err != nil {
		return Refitted{}, err
	}
	var (
		res     Refitted
		open    []judged
		entries = slices.Clone(changed)
	)
	for _, j := range all {
		if j.unfit != nil {
			res.Unfit = append(res.Unfit, *j.unfit)
		}
		if slices.ContainsFunc(changed, j.same) {
			continue
		}
		j.off = j.unfit != nil
		if j.off && !lo.Some(r.Disable, j.channels) {
			open = append(open, j)
		}
		entries = append(entries, j.entry)
	}
	if len(open) > 0 && !r.DryRun {
		return Refitted{}, m.unsettled(ctx, open)
	}
	if err = m.move(ctx, entries); err != nil {
		return Refitted{}, err
	}
	conflicts, err := m.conflicts(ctx, changed)
	if err != nil {
		return Refitted{}, err
	}
	if err = m.refuse(ctx, conflicts); err != nil {
		return Refitted{}, err
	}
	if res.Result, err = m.result(ctx, changed); err != nil {
		return Refitted{}, err
	}
	for _, e := range entries {
		// The result has the notes of the changes that moved.
		if e.change < 0 || e.still {
			res.adjust(e)
		}
	}
	if err = m.redeployAll(ctx, users, all, &res.Result); err != nil {
		return Refitted{}, err
	}
	return res, nil
}

// sortedUsers returns the tasks that use the device with id, by name.
func (m *mover) sortedUsers(ctx context.Context, id resource.ID) ([]*loaded, error) {
	users, err := m.users(ctx, id)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(users, func(a, b *loaded) int {
		return cmp.Or(
			strings.Compare(a.Name, b.Name),
			strings.Compare(a.Key.String(), b.Key.String()),
		)
	})
	return slices.Compact(users), nil
}

// judge returns the enabled entries of the replaced device in users, each with whether
// it can stay at its address.
func (m *mover) judge(ctx context.Context, users []*loaded) ([]judged, error) {
	var all []judged
	for _, l := range users {
		if !l.store.Places() {
			continue
		}
		seen := make(set.Set[string])
		for _, p := range l.points {
			if p.Device != m.replaced || p.Disabled || seen.Contains(p.Entry) {
				continue
			}
			seen.Add(p.Entry)
			j := judged{
				entry:     newEntry(-1, l, p.Entry, Spot{Address: p.Address}),
				exclusive: l.store.Sharing() == config.NotShared,
			}
			if len(j.channels) == 0 {
				// Neither Refit.Changes nor Refit.Disable can name the entry.
				continue
			}
			fit, err := m.place(ctx, l, j.entry)
			switch {
			case errors.Is(err, validate.ErrValidation):
				j.refuse(err.Error())
				j.unfit.NoAddress = errors.Is(err, config.ErrNoAddress)
			case err != nil:
				return nil, err
			case fit.Confirm != "":
				j.refuse(fit.Confirm)
				j.confirm = true
			}
			all = append(all, j)
		}
	}
	return all, m.pair(ctx, all)
}

// refused reports whether the entry cannot stay at its address, whatever a person
// picks.
func (j *judged) refused() bool { return j.unfit != nil && !j.confirm }

// refuse sets why the entry cannot stay at its address.
func (j *judged) refuse(reason string) {
	j.confirm = false
	j.unfit = &Unfit{
		Channels: j.channels, Address: j.from.Address, Task: j.task, Reason: reason,
	}
}

// pair refuses one entry of each two that would share a terminal. One that fits stays
// before one that a person must confirm, then an output before an input, and then the
// first one.
func (m *mover) pair(ctx context.Context, all []judged) error {
	for i := range all {
		a := &all[i]
		if a.refused() {
			continue
		}
		l, err := m.load(ctx, a.task)
		if err != nil {
			return err
		}
		terminal, err := m.sameTerminal(ctx, l, config.Point{
			Device: a.from.Device, Address: a.from.Address,
		})
		if err != nil {
			return err
		}
		for k := i + 1; k < len(all) && len(terminal) > 0; k++ {
			b := &all[k]
			if b.refused() || a.confirm && b.confirm ||
				!slices.Contains(terminal, b.from.Address) {
				continue
			}
			stays, goes := a, b
			if a.confirm || !b.confirm && b.exclusive && !a.exclusive {
				stays, goes = b, a
			}
			name, err := m.nameOf(ctx, stays.channels)
			if err != nil {
				return err
			}
			goes.refuse(fmt.Sprintf(
				"%s shares its terminal with %s, which %s uses",
				goes.from.Address, stays.from.Address, name,
			))
			if goes == a {
				break
			}
		}
	}
	return nil
}

// nameOf returns the name of the first of channels.
func (m *mover) nameOf(ctx context.Context, channels channel.Keys) (string, error) {
	const other = "another channel"
	if len(channels) == 0 {
		return other, nil
	}
	return m.name(ctx, channel.ResourceID(channels[0]), other)
}

// unsettled returns the error for entries that do not fit and that the caller did not
// say what to do with.
func (m *mover) unsettled(ctx context.Context, open []judged) error {
	reasons := make([]string, len(open))
	for i, j := range open {
		name, err := m.nameOf(ctx, j.channels)
		if err != nil {
			return err
		}
		reasons[i] = fmt.Sprintf("%s (%s)", name, j.unfit.Reason)
	}
	return validate.PathedError(validate.Errorf(
		"these channels do not fit the replacement: %s. Give each one another address, "+
			"or switch it off",
		strings.Join(reasons, ", "),
	), "changes")
}

// redeployAll adds the running tasks of users to what res stops and deploys: each one
// takes the new ports at its next start.
func (m *mover) redeployAll(
	ctx context.Context,
	users []*loaded,
	all []judged,
	res *Result,
) error {
	// A task that all held no entry of was off before.
	for _, j := range lo.UniqBy(all, func(j judged) task.Key { return j.from.Task }) {
		l, err := m.load(ctx, j.from.Task)
		if err != nil {
			return err
		}
		if len(l.entries()) > 0 && l.off() && !slices.Contains(res.AllOff, l.Key) {
			res.AllOff = append(res.AllOff, l.Key)
		}
	}
	keys := lo.Map(users, func(l *loaded, _ int) task.Key { return l.Key })
	running, err := task.Running(ctx, m.tx, m.svc.cfg.Status, keys)
	if err != nil {
		return err
	}
	for _, key := range running {
		if slices.Contains(res.AllOff, key) || slices.Contains(res.Emptied, key) {
			res.Deploy = lo.Without(res.Deploy, key)
			res.Stop = lo.Union(res.Stop, []task.Key{key})
		} else {
			res.Deploy = lo.Union(res.Deploy, []task.Key{key})
		}
	}
	return nil
}
