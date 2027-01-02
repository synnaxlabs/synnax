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
	"context"
	"encoding/json/v2"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// Writer moves channels in one transaction. It deploys nothing: a running task keeps
// its addresses until the next deploy.
type Writer struct {
	svc     *Service
	tx      gorp.Tx
	visible func(resource.ID) bool
}

// Apply makes all changes or none. It checks the addresses after the last change, so
// the order of changes that swap addresses or pass one on does not matter. When swap is
// true, an entry that holds the target of a change goes to the address that the change
// leaves.
//
// Apply returns an error wrapping validate.ErrValidation, with the path of each change
// that fails, when no entry or several hold the channel, the entry cannot use the
// address, several tasks could take the channel, or another entry holds the address and
// swap is false.
func (w Writer) Apply(
	ctx context.Context,
	changes []Change,
	swap bool,
) (Result, error) {
	m := &mover{Writer: w, snap: w.tx}
	entries, err := m.resolve(ctx, changes)
	if err != nil {
		return Result{}, err
	}
	if err = m.move(ctx, entries); err != nil {
		return Result{}, err
	}
	conflicts, err := m.conflicts(ctx, entries)
	if err != nil {
		return Result{}, err
	}
	if swap && len(conflicts) > 0 {
		swapped, err := m.swap(ctx, conflicts, entries)
		if err != nil {
			return Result{}, err
		}
		if err = m.move(ctx, swapped); err != nil {
			return Result{}, err
		}
		entries = append(entries, swapped...)
		if conflicts, err = m.conflicts(ctx, entries); err != nil {
			return Result{}, err
		}
	}
	if err = m.refuse(ctx, conflicts); err != nil {
		return Result{}, err
	}
	return m.result(ctx, entries)
}

// loaded is a task as the transaction has it.
type loaded struct {
	task.Task
	store  config.Store
	points []config.Point
}

// entries returns the config entries of the task.
func (l *loaded) entries() []any {
	list, _ := l.Config[config.EntriesField].([]any)
	return list
}

// entry returns a copy of the config entry with key.
func (l *loaded) entry(key string) (map[string]any, error) {
	for _, e := range l.entries() {
		if fields, ok := e.(map[string]any); ok && fields["key"] == key {
			return clone(fields)
		}
	}
	return nil, config.EntryNotFound(key)
}

// tared returns the ones of channels that have a tare.
func (l *loaded) tared(channels channel.Keys) channel.Keys {
	return lo.Filter(channels, func(key channel.Key, _ int) bool {
		return slices.ContainsFunc(l.Tares, func(t task.Tare) bool {
			return t.Channel == key
		})
	})
}

// at returns the points of the entry with key.
func (l *loaded) at(key string) []config.Point {
	return lo.Filter(l.points, func(p config.Point, _ int) bool {
		return p.Entry == key
	})
}

func clone[M ~map[string]any](m M) (M, error) {
	b, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	var out M
	if err = json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// entry is a config entry that moves.
type entry struct {
	// change is the index of its Change, or -1 for an entry that no Change names.
	change int
	// task and key name the entry. A move to another task changes them.
	task task.Key
	key  string
	// join is the task that the entry must go to, or nil for the default one.
	join     *task.Key
	channels channel.Keys
	from, to Place
	// still is whether the entry is at its target already.
	still bool
	// off is whether the entry is switched off instead of moved.
	off bool
	// notes say what the entry loses at its target.
	notes []string
	// tared are the channels whose tare ends.
	tared channel.Keys
}

// fail returns err at field of the change of the entry.
func (e *entry) fail(err error, field string) error {
	if e.change < 0 {
		return err
	}
	return failAt(e.change, err, field)
}

func failAt(change int, err error, field string) error {
	return validate.PathedError(err, "changes", strconv.Itoa(change), field)
}

// mover holds what one call of a Writer or of Service.Takes reads.
type mover struct {
	Writer
	// snap reads the records. It is tx when the call writes.
	snap gorp.Snapshot
	// tasks caches the tasks until a move changes them.
	tasks map[task.Key]*loaded
	// left holds the tasks that lost entries.
	left    []task.Key
	created []task.Key
	// replaced is the device that gets the ports of replacement, or the zero ID.
	replaced, replacement resource.ID
}

// portsOf returns the device whose ports decide what fits on the device with id.
func (m *mover) portsOf(id resource.ID) resource.ID {
	if !id.IsZero() && id == m.replaced {
		return m.replacement
	}
	return id
}

// name returns the quoted name of the record with id, or other when the subject cannot
// see it or it has no name.
func (m *mover) name(
	ctx context.Context,
	id resource.ID,
	other string,
) (string, error) {
	if m.visible != nil && !m.visible(id) {
		return other, nil
	}
	names, err := m.svc.cfg.Names(ctx, m.snap, []resource.ID{id})
	if err != nil || names[0] == "" {
		return other, err
	}
	return names[0], nil
}

func (m *mover) load(ctx context.Context, key task.Key) (*loaded, error) {
	if l, ok := m.tasks[key]; ok {
		return l, nil
	}
	l := &loaded{}
	if err := m.svc.cfg.Task.NewRetrieve().
		Where(task.MatchKeys(key)).
		Entry(&l.Task).
		Exec(ctx, m.snap); err != nil {
		return nil, err
	}
	var ok bool
	if l.store, ok = m.svc.cfg.Configs.Store(l.Type); !ok {
		return nil, validate.Errorf("unknown task type %q", l.Type)
	}
	var err error
	if l.points, err = l.store.Points(ctx, m.snap, key); err != nil {
		return nil, err
	}
	if m.tasks == nil {
		m.tasks = make(map[task.Key]*loaded)
	}
	m.tasks[key] = l
	return l, nil
}

// users returns the tasks whose config uses the record with id.
func (m *mover) users(ctx context.Context, id resource.ID) ([]*loaded, error) {
	holders, err := m.svc.cfg.DB.Uses(
		ctx, m.snap, gorp.Target{Table: string(id.Type), Key: id.Key},
	)
	if err != nil {
		return nil, err
	}
	var tasks []*loaded
	for _, holder := range holders {
		id, ok := config.NewHolders().TaskOf(holder)
		if !ok {
			continue
		}
		key, err := uuid.Parse(id.Key)
		if err != nil {
			return nil, err
		}
		l, err := m.load(ctx, key)
		if err != nil {
			return nil, err
		}
		tasks = append(tasks, l)
	}
	return tasks, nil
}

// newEntry returns the entry with key of l on its way to a spot.
func newEntry(change int, l *loaded, key string, to Spot) *entry {
	points := l.at(key)
	e := &entry{
		change: change, task: l.Key, key: key,
		from: Place{
			Task: l.Key, TaskName: l.Name,
			Spot: Spot{Device: points[0].Device, Address: points[0].Address},
		},
		to: Place{Spot: to},
	}
	for _, p := range points {
		if p.Channel != 0 {
			e.channels = append(e.channels, p.Channel)
		}
	}
	if to.Device.IsZero() {
		e.to.Device = e.from.Device
	}
	return e
}

// resolve finds the entry of each change. Changes that name one entry are one move.
func (m *mover) resolve(ctx context.Context, changes []Change) ([]*entry, error) {
	var (
		entries []*entry
		errs    []error
	)
	for i, c := range changes {
		e, err := m.find(ctx, i, c)
		if err != nil {
			if !errors.Is(err, validate.ErrValidation) {
				return nil, err
			}
			errs = append(errs, err)
			continue
		}
		j := slices.IndexFunc(entries, func(o *entry) bool {
			return o.task == e.task && o.key == e.key
		})
		if j < 0 {
			entries = append(entries, e)
		} else if o := entries[j]; o.to != e.to || !samePointee(o.join, e.join) {
			errs = append(errs, e.fail(validate.Errorf(
				"the channel shares its address with another channel of the changes, "+
					"which goes to %s", o.to.Address,
			), "to"))
		}
	}
	return entries, errors.Join(errs...)
}

func samePointee[T comparable](a, b *T) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// storedKey returns the key that text spells as records store it, or text when it is
// not a key.
func storedKey(text string) string {
	if key, err := uuid.Parse(text); err == nil {
		return key.String()
	}
	return text
}

// find returns the entry that c moves.
func (m *mover) find(ctx context.Context, i int, c Change) (*entry, error) {
	c.Device, c.FromDevice = storedKey(c.Device), storedKey(c.FromDevice)
	id := channel.ResourceID(c.Channel)
	users, err := m.users(ctx, id)
	if err != nil {
		return nil, err
	}
	var (
		found  []*entry
		places []string
		used   bool
	)
	for _, l := range users {
		seen := make(set.Set[string])
		for _, p := range l.points {
			if p.Channel != c.Channel || p.Entry == "" || !l.store.Places() {
				continue
			}
			used = true
			if leaves, err := m.leaves(ctx, c, p); err != nil {
				return nil, err
			} else if !leaves || seen.Contains(p.Entry) {
				continue
			}
			seen.Add(p.Entry)
			e := newEntry(i, l, p.Entry, Spot{Address: c.To})
			e.join = c.Task
			found = append(found, e)
			in, err := m.name(ctx, task.ResourceID(l.Key), "another task")
			if err != nil {
				return nil, err
			}
			places = append(places, fmt.Sprintf("%s in %s", p.Address, in))
		}
	}
	if len(found) == 1 {
		return found[0], m.findDevice(ctx, found[0], c)
	}
	name, err := m.name(ctx, id, "the channel")
	if err != nil {
		return nil, err
	}
	switch {
	case len(found) > 1:
		slices.Sort(places)
		return nil, failAt(i, validate.Errorf(
			"%s is at several addresses: %v. Say which one it leaves", name, places,
		), "from")
	case used:
		return nil, failAt(i, validate.Errorf(
			"%s is not at %s",
			name, strings.TrimSpace(c.FromDevice+" "+c.From),
		), "from")
	default:
		return nil, failAt(i, validate.Errorf(
			"no task reads or writes %s on a device", name,
		), "channel")
	}
}

// leaves returns whether c moves the entry of p.
func (m *mover) leaves(ctx context.Context, c Change, p config.Point) (bool, error) {
	if c.From != "" && c.From != p.Address {
		return false, nil
	}
	if c.FromDevice == "" || c.FromDevice == p.Device.Key {
		return true, nil
	}
	if p.Device.IsZero() {
		return false, nil
	}
	name, err := m.name(ctx, p.Device, "")
	return name == c.FromDevice, err
}

// findDevice sets the target device of e when c gives its key or its name.
func (m *mover) findDevice(ctx context.Context, e *entry, c Change) error {
	if c.Device == "" || c.Device == e.from.Device.Key {
		return nil
	}
	if e.from.Device.IsZero() {
		return e.fail(validate.Errorf(
			"the channel is on no device yet, so %s can be of any kind", c.Device,
		), "device")
	}
	ids, err := m.devices(ctx, e.from.Device.Type, c.Device)
	if err != nil {
		return err
	}
	switch len(ids) {
	case 0:
		return e.fail(validate.Errorf(
			"no device of the kind that the channel uses is named %s", c.Device,
		), "device")
	case 1:
		e.to.Device = ids[0]
		return nil
	}
	return e.fail(validate.Errorf(
		"%d devices are named %s", len(ids), c.Device,
	), "device")
}

// devices returns the devices of type t that the subject can see and whose key or name
// is text.
func (m *mover) devices(
	ctx context.Context,
	t resource.Type,
	text string,
) (ids []resource.ID, err error) {
	if _, notKey := uuid.Parse(text); notKey != nil {
		ids, err = m.svc.cfg.Named(ctx, m.tx, t, text)
	} else {
		ids = []resource.ID{{Type: t, Key: text}}
		var names []string
		if names, err = m.svc.cfg.Names(ctx, m.tx, ids); err == nil && names[0] == "" {
			return nil, nil
		}
	}
	if err != nil || m.visible == nil {
		return ids, err
	}
	return lo.Filter(
		ids,
		func(id resource.ID, _ int) bool { return m.visible(id) },
	), nil
}

// group is the entries that leave one task for one device.
type group struct {
	from    *loaded
	device  resource.ID
	entries []*entry
}

// edits collects the actions of each task until all entries have a place.
type edits struct {
	actions map[task.Key][]task.Action
	order   []task.Key
	// keys holds the entry keys of each task that entries join, in order.
	keys map[task.Key][]string
	made []*made
}

// made is a task that the writer creates.
type made struct {
	device  resource.ID
	like    *loaded
	list    []any
	entries []*entry
}

func (e *edits) add(key task.Key, actions ...task.Action) {
	if _, ok := e.actions[key]; !ok {
		e.order = append(e.order, key)
	}
	e.actions[key] = append(e.actions[key], actions...)
}

// move writes the new place of each entry.
func (m *mover) move(ctx context.Context, entries []*entry) error {
	var (
		groups []*group
		errs   []error
		out    = &edits{
			actions: make(map[task.Key][]task.Action),
			keys:    make(map[task.Key][]string),
		}
		// invalid keeps the errors that the caller can fix, and returns the others.
		invalid = func(err error) error {
			if !errors.Is(err, validate.ErrValidation) {
				return err
			}
			errs = append(errs, err)
			return nil
		}
	)
	for _, e := range entries {
		from, err := m.load(ctx, e.task)
		if err != nil {
			return err
		}
		stays := e.join == nil || *e.join == e.task
		if stays {
			if stays, err = from.store.Beside(
				ctx, m.tx, e.from.Device, e.to.Device,
			); err != nil {
				return err
			}
		}
		if stays {
			if err = invalid(m.stay(ctx, from, e, out)); err != nil {
				return err
			}
			continue
		}
		if groups, err = m.assign(ctx, groups, from, e); err != nil {
			return err
		}
	}
	for _, g := range groups {
		if err := invalid(m.leave(ctx, g, out)); err != nil {
			return err
		}
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	return m.write(ctx, out)
}

// assign adds e to the group of the entries that can share a task with it.
func (m *mover) assign(
	ctx context.Context,
	groups []*group,
	from *loaded,
	e *entry,
) ([]*group, error) {
	for _, g := range groups {
		if g.from != from || !samePointee(g.entries[0].join, e.join) {
			continue
		}
		beside, err := from.store.Beside(ctx, m.tx, g.device, e.to.Device)
		if err != nil {
			return nil, err
		}
		if beside {
			g.entries = append(g.entries, e)
			return groups, nil
		}
	}
	return append(groups, &group{
		from: from, device: e.to.Device, entries: []*entry{e},
	}), nil
}

// place returns how e fits its new address.
func (m *mover) place(ctx context.Context, l *loaded, e *entry) (config.Fit, error) {
	at := config.Point{
		Entry: e.key, Device: m.portsOf(e.to.Device), Address: e.to.Address,
	}
	fit, err := l.store.Place(ctx, m.tx, l.Key, at)
	if errors.Is(err, validate.ErrValidation) {
		err = e.fail(err, "to")
	}
	if err != nil {
		return config.Fit{}, err
	}
	if at.Device != e.to.Device {
		// The entry keeps its device, which gets the ports.
		fit.Edits = lo.Reject(fit.Edits, func(s patch.Set, _ int) bool {
			return slices.Equal(s.Path, []string{config.DeviceField})
		})
	}
	return fit, nil
}

// stay moves e inside its task.
func (m *mover) stay(ctx context.Context, l *loaded, e *entry, out *edits) error {
	fit := config.Fit{Edits: []patch.Set{{Path: []string{"disabled"}, Value: true}}}
	if !e.off {
		var err error
		if fit, err = m.place(ctx, l, e); err != nil {
			return err
		}
	}
	e.notes = fit.Notes
	e.still = len(fit.Edits) == 0 && e.from.Device == e.to.Device
	if !e.still {
		e.tared = l.tared(e.channels)
	}
	for _, s := range fit.Edits {
		out.add(l.Key, task.NewSetAction(task.SetPayload{
			Path: slices.Concat(
				[]string{"config", config.EntriesField, e.key},
				s.Path,
			),
			Value: s.Value,
		}))
	}
	return nil
}

// leave finds the task that g goes to, and moves its entries there.
func (m *mover) leave(ctx context.Context, g *group, out *edits) error {
	to, err := m.destination(ctx, g)
	if err != nil {
		return err
	}
	if to == nil && len(g.entries) == len(g.from.entries()) {
		if g.from.store.OneDevice() {
			out.add(g.from.Key, task.NewSetAction(task.SetPayload{
				Path: []string{"config", config.DeviceField}, Value: g.device.Key,
			}))
		}
		var errs []error
		for _, e := range g.entries {
			errs = append(errs, m.stay(ctx, g.from, e, out))
		}
		return errors.Join(errs...)
	}
	var (
		next *made
		errs []error
	)
	if to == nil {
		if next, err = m.makeTask(ctx, g, out); err != nil {
			return err
		}
	}
	if !slices.Contains(m.left, g.from.Key) {
		m.left = append(m.left, g.from.Key)
	}
	for _, e := range g.entries {
		fit, err := m.place(ctx, g.from, e)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		e.notes, e.tared = fit.Notes, g.from.tared(e.channels)
		value, err := g.from.entry(e.key)
		if err != nil {
			return err
		}
		for _, s := range fit.Edits {
			if err = s.Apply(value); err != nil {
				return err
			}
		}
		out.add(g.from.Key, task.NewRemoveAction(task.RemovePayload{
			Path: []string{"config", config.EntriesField}, Key: e.key,
		}))
		if next != nil {
			e.key = freeKey(keysOf(next.list), e.key)
			value["key"] = e.key
			next.list = append(next.list, value)
			next.entries = append(next.entries, e)
			continue
		}
		m.join(to, e, value, out)
	}
	return errors.Join(errs...)
}

func keysOf(list []any) []string {
	return lo.FilterMap(list, func(e any, _ int) (string, bool) {
		fields, _ := e.(map[string]any)
		key, ok := fields["key"].(string)
		return key, ok
	})
}

// freeKey returns key, or a new key when taken holds it.
func freeKey(taken []string, key string) string {
	if slices.Contains(taken, key) {
		return uuid.New().String()
	}
	return key
}

// join adds e with the fields value to the end of the task to.
func (m *mover) join(to *loaded, e *entry, value map[string]any, out *edits) {
	keys, ok := out.keys[to.Key]
	if !ok {
		keys = keysOf(to.entries())
	}
	e.task, e.key = to.Key, freeKey(keys, e.key)
	value["key"] = e.key
	insert := task.InsertPayload{
		Path:  []string{"config", config.EntriesField},
		Value: value,
	}
	if len(keys) > 0 {
		insert.After = &keys[len(keys)-1]
	}
	out.keys[to.Key] = append(slices.Clip(keys), e.key)
	out.add(to.Key, task.NewInsertAction(insert))
}

// destination returns the task that the entries of g join, or nil when no task uses the
// device.
func (m *mover) destination(ctx context.Context, g *group) (*loaded, error) {
	if key := g.entries[0].join; key != nil {
		return m.named(ctx, g, *key)
	}
	var tasks []task.Task
	if err := m.svc.cfg.Task.NewRetrieve().
		Where(task.And(task.MatchTypes(g.from.Type), task.MatchInternal(false))).
		Entries(&tasks).
		Exec(ctx, m.tx); err != nil {
		return nil, err
	}
	var on, beside []*loaded
	for _, t := range tasks {
		if t.Key == g.from.Key {
			continue
		}
		l, err := m.load(ctx, t.Key)
		if err != nil {
			return nil, err
		}
		devices := l.devices(g.device.Type)
		if slices.Contains(devices, g.device) {
			on = append(on, l)
			continue
		}
		if len(devices) == 0 {
			continue
		}
		ok, err := l.store.Beside(ctx, m.tx, devices[0], g.device)
		if err != nil {
			return nil, err
		}
		if ok {
			beside = append(beside, l)
		}
	}
	if len(on) == 0 {
		on = beside
	}
	switch len(on) {
	case 0:
		return nil, nil
	case 1:
		return on[0], nil
	}
	var names []string
	for _, l := range on {
		name, err := m.name(ctx, task.ResourceID(l.Key), "another task")
		if err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	slices.Sort(names)
	return nil, g.fail(validate.Errorf(
		"several tasks use the device: %v. Say which one the channel joins", names,
	), "task")
}

// fail returns err at field of the change of each entry.
func (g *group) fail(err error, field string) error {
	return errors.Join(lo.Map(g.entries, func(e *entry, _ int) error {
		return e.fail(err, field)
	})...)
}

// devices returns the devices of type t that the config of l names.
func (l *loaded) devices(t resource.Type) []resource.ID {
	if l.store.OneDevice() {
		key, ok := l.Config[config.DeviceField].(string)
		if !ok {
			return nil
		}
		return []resource.ID{{Type: t, Key: key}}
	}
	return lo.Uniq(lo.FilterMap(
		l.points,
		func(p config.Point, _ int) (resource.ID, bool) {
			return p.Device, p.Device.Type == t
		},
	))
}

// named returns the task with key when the entries of g can join it.
func (m *mover) named(ctx context.Context, g *group, key task.Key) (*loaded, error) {
	l, err := m.load(ctx, key)
	if err != nil {
		return nil, err
	}
	if l.Type != g.from.Type {
		return nil, g.fail(validate.Errorf(
			"the channel cannot join %s, a task of another kind", l.Name,
		), "task")
	}
	devices := l.devices(g.device.Type)
	if len(devices) == 0 && !l.store.OneDevice() {
		return l, nil
	}
	for _, d := range devices {
		ok, err := l.store.Beside(ctx, m.tx, d, g.device)
		if err != nil {
			return nil, err
		}
		if ok {
			return l, nil
		}
	}
	return nil, g.fail(validate.Errorf("%s cannot use the device", l.Name), "task")
}

// makeTask returns the new task that the entries of g go to.
func (m *mover) makeTask(ctx context.Context, g *group, out *edits) (*made, error) {
	for _, n := range out.made {
		if n.like.Type != g.from.Type {
			continue
		}
		ok, err := g.from.store.Beside(ctx, m.tx, n.device, g.device)
		if err != nil {
			return nil, err
		}
		if ok {
			return n, nil
		}
	}
	n := &made{device: g.device, like: g.from}
	out.made = append(out.made, n)
	return n, nil
}

// write writes out, and gives each entry its new task.
func (m *mover) write(ctx context.Context, out *edits) error {
	tasks := m.svc.cfg.Task.NewWriter(m.tx)
	for _, key := range out.order {
		if _, err := tasks.Apply(ctx, key, out.actions[key]...); err != nil {
			return err
		}
	}
	for _, n := range out.made {
		if len(n.list) == 0 {
			continue
		}
		cfg, err := clone(n.like.Config)
		if err != nil {
			return err
		}
		cfg[config.EntriesField] = n.list
		if n.like.store.OneDevice() {
			cfg[config.DeviceField] = n.device.Key
		}
		names, err := m.svc.cfg.Names(ctx, m.tx, []resource.ID{n.device})
		if err != nil {
			return err
		}
		t := task.Task{
			Name:    lo.CoalesceOrEmpty(names[0], n.like.Name),
			Type:    n.like.Type,
			Config:  cfg,
			Project: n.like.Project,
		}
		if err = tasks.WithRenameIfTaken(true).Create(ctx, &t); err != nil {
			return err
		}
		m.created = append(m.created, t.Key)
		for _, e := range n.entries {
			e.task = t.Key
		}
	}
	m.tasks = nil
	return nil
}

// conflict is an entry at an address that another entry holds.
type conflict struct {
	entry  *entry
	holder *loaded
	point  config.Point
}

// shared returns whether the two addresses are different names of one terminal. The two
// entries are then of different kinds and cannot swap.
func (c conflict) shared() bool { return c.point.Address != c.entry.to.Address }

// conflicts returns the entries that share an address that only one can use.
func (m *mover) conflicts(ctx context.Context, entries []*entry) ([]conflict, error) {
	var found []conflict
	for _, e := range entries {
		if e.still && m.replaced.IsZero() {
			continue
		}
		l, err := m.load(ctx, e.task)
		if err != nil {
			return nil, err
		}
		at := l.at(e.key)[0]
		e.to = Place{
			Task: l.Key, TaskName: l.Name,
			Device: at.Device, Address: at.Address,
		}
		if at.Disabled || l.store.Sharing() == config.Shared {
			continue
		}
		terminal, err := m.sameTerminal(ctx, l, at)
		if err != nil {
			return nil, err
		}
		others := []*loaded{l}
		if l.store.Sharing() == config.NotShared || len(terminal) > 0 {
			if others, err = m.users(ctx, at.Device); err != nil {
				return nil, err
			}
		}
		for _, o := range others {
			if p, ok := holding(o, l, at, terminal); ok {
				found = append(found, conflict{entry: e, holder: o, point: p})
				break
			}
		}
	}
	return found, nil
}

// sameTerminal returns the other names of the terminal of at.
func (m *mover) sameTerminal(
	ctx context.Context,
	l *loaded,
	at config.Point,
) ([]string, error) {
	at.Device = m.portsOf(at.Device)
	return l.store.SameTerminal(ctx, m.tx, at)
}

// holding returns the point of o that keeps the entry of l at at from its address.
// terminal is the other names of the address.
func holding(
	o, l *loaded,
	at config.Point,
	terminal []string,
) (config.Point, bool) {
	exclusive := o.Key == l.Key ||
		(o.Type == l.Type && l.store.Sharing() == config.NotShared)
	return lo.Find(o.points, func(p config.Point) bool {
		if p.Disabled || p.Device != at.Device ||
			(o.Key == l.Key && p.Entry == at.Entry) {
			return false
		}
		return (exclusive && p.Address == at.Address) ||
			slices.Contains(terminal, p.Address)
	})
}

// swap returns the moves of the holders in conflicts to the addresses that the entries
// left.
func (m *mover) swap(
	ctx context.Context,
	conflicts []conflict,
	entries []*entry,
) ([]*entry, error) {
	var swapped []*entry
	for _, c := range conflicts {
		if c.shared() {
			continue
		}
		same := func(o *entry) bool {
			return o.task == c.holder.Key && o.key == c.point.Entry
		}
		if slices.ContainsFunc(entries, same) || slices.ContainsFunc(swapped, same) {
			continue
		}
		e := newEntry(-1, c.holder, c.point.Entry, c.entry.from.Spot)
		beside, err := c.holder.store.Beside(
			ctx, m.tx, e.from.Device, e.to.Device,
		)
		if err != nil {
			return nil, err
		}
		if !beside {
			e.join = &c.entry.from.Task
		}
		swapped = append(swapped, e)
	}
	return swapped, nil
}

// refuse returns an error that names the holder of each conflict.
func (m *mover) refuse(ctx context.Context, conflicts []conflict) error {
	var errs []error
	for _, c := range conflicts {
		holder, err := m.name(
			ctx, channel.ResourceID(c.point.Channel), "another channel",
		)
		if err != nil {
			return err
		}
		in, err := m.name(ctx, task.ResourceID(c.holder.Key), "another task")
		if err != nil {
			return err
		}
		taken := c.point.Address
		if c.shared() {
			taken = fmt.Sprintf(
				"%s is on the terminal of %s, which", c.entry.to.Address, taken,
			)
		}
		errs = append(errs, c.entry.fail(validate.Errorf(
			"%s is taken by %s in %s", taken, holder, in,
		), "to"))
	}
	return errors.Join(errs...)
}

// result returns what the moves of entries changed.
func (m *mover) result(ctx context.Context, entries []*entry) (Result, error) {
	res := Result{Created: m.created}
	for _, e := range entries {
		if e.still {
			continue
		}
		res.Moved = append(res.Moved, Moved{
			Channels: e.channels, From: e.from, To: e.to,
		})
		res.adjust(e)
		if err := m.needs(ctx, &res, e); err != nil {
			return Result{}, err
		}
	}
	for _, key := range m.left {
		l, err := m.load(ctx, key)
		if err != nil {
			return Result{}, err
		}
		if len(l.entries()) == 0 {
			res.Emptied = append(res.Emptied, key)
		} else if l.off() {
			res.AllOff = append(res.AllOff, key)
		}
	}
	if err := m.redeploy(ctx, &res); err != nil {
		return Result{}, err
	}
	if err := m.nameDevices(ctx, res.Moved); err != nil {
		return Result{}, err
	}
	return res, nil
}

// off returns whether the task skips all its entries.
func (l *loaded) off() bool {
	return lo.EveryBy(l.points, func(p config.Point) bool { return p.Disabled })
}

// adjust adds what e loses to r.
func (r *Result) adjust(e *entry) {
	for _, note := range e.notes {
		i := slices.IndexFunc(r.Adjusted, func(a Adjusted) bool {
			return a.Note == note
		})
		if i < 0 {
			i = len(r.Adjusted)
			r.Adjusted = append(r.Adjusted, Adjusted{Note: note})
		}
		r.Adjusted[i].Channels = append(r.Adjusted[i].Channels, e.channels...)
	}
	r.ClearedTares = append(r.ClearedTares, e.tared...)
}

// needs adds to res the channels to check after the move of e: its own when it is on
// another device, and each one that needs the address that it left.
func (m *mover) needs(ctx context.Context, res *Result, e *entry) error {
	if e.from.Device != e.to.Device {
		l, err := m.load(ctx, e.task)
		if err != nil {
			return err
		}
		for _, address := range l.at(e.key)[0].Needs {
			res.need(e.channels, address)
		}
	}
	if e.from.Device.IsZero() {
		return nil
	}
	users, err := m.users(ctx, e.from.Device)
	if err != nil {
		return err
	}
	for _, l := range users {
		for _, p := range l.points {
			if p.Device == e.from.Device && slices.Contains(p.Needs, e.from.Address) {
				res.need(channel.Keys{p.Channel}, e.from.Address)
			}
		}
	}
	return nil
}

// nameDevices sets the names of the devices that entries moved between.
func (m *mover) nameDevices(ctx context.Context, moved []Moved) error {
	names := make(map[resource.ID]string)
	for i := range moved {
		for _, p := range []*Place{&moved[i].From, &moved[i].To} {
			if p.Device.IsZero() {
				continue
			}
			name, ok := names[p.Device]
			if !ok {
				var err error
				if name, err = m.name(ctx, p.Device, ""); err != nil {
					return err
				}
				names[p.Device] = name
			}
			p.DeviceName = name
		}
	}
	return nil
}

// need adds the first of channels to the channels to check.
func (r *Result) need(channels channel.Keys, address string) {
	if len(channels) == 0 || channels[0] == 0 {
		return
	}
	n := Need{Channel: channels[0], Address: address}
	if !slices.Contains(r.Needs, n) {
		r.Needs = append(r.Needs, n)
	}
}

// redeploy sets what res stops and deploys.
func (m *mover) redeploy(ctx context.Context, res *Result) error {
	// A task gives an entry to another, or an address that the other then takes.
	type gift struct{ from, to task.Key }
	var (
		gives, takes, stays []task.Key
		gifts               []gift
		held                = make(map[Spot][]task.Key, len(res.Moved))
	)
	for _, e := range res.Moved {
		held[e.From.Spot] = append(held[e.From.Spot], e.From.Task)
		if e.From.Task == e.To.Task {
			stays = append(stays, e.To.Task)
			continue
		}
		gives = append(gives, e.From.Task)
		takes = append(takes, e.To.Task)
		gifts = append(gifts, gift{from: e.From.Task, to: e.To.Task})
	}
	for _, e := range res.Moved {
		for _, from := range held[e.To.Spot] {
			gifts = append(gifts, gift{from: from, to: e.To.Task})
		}
	}
	changed := lo.Uniq(slices.Concat(gives, takes, stays))
	keys, err := task.Running(ctx, m.tx, m.svc.cfg.Status, changed)
	if err != nil {
		return err
	}
	running, deployed := set.New(keys...), set.New(keys...)
	for _, e := range res.Moved {
		if running.Contains(e.From.Task) {
			deployed.Add(e.To.Task)
		}
	}
	for i, key := range changed {
		// The Driver refuses a task with no entry that is on.
		emptied := slices.Contains(res.Emptied, key) ||
			slices.Contains(res.AllOff, key)
		if deployed.Contains(key) && !emptied {
			res.Deploy = append(res.Deploy, key)
		}
		// The Driver refuses an output that another task still holds.
		late := slices.ContainsFunc(gifts, func(g gift) bool {
			return g.from == key && deployed.Contains(g.to) &&
				slices.Contains(changed[:i], g.to)
		})
		if running.Contains(key) && (emptied || late) {
			res.Stop = append(res.Stop, key)
		}
	}
	return nil
}
