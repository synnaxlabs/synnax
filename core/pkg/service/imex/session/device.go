// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package session

import (
	"cmp"
	"maps"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// named is what a file of a unit names another record of the unit by.
type named struct {
	typ resource.Type
	// path is the name alone for a device (record.path).
	path string
}

// nameOf returns what the files of the unit name r by.
func nameOf(r *unitRecord) named { return named{typ: r.typ, path: r.linkName()} }

var (
	errNoDevice = errors.Wrap(
		validate.ErrValidation,
		"a scan finds this device, so a person must pick the device that it is, or "+
			"leave the file out",
	)
	errDeviceAndKeep = errors.Wrap(
		validate.ErrValidation, "pick its device or leave it out, not both",
	)
	errManyRacks = errors.Wrap(
		validate.ErrValidation, "needs a rack, and more than one fits",
	)
)

// notFree returns the validation error for a pick of id for the file of a found device
// of type t that cannot be id.
func notFree(id resource.ID, t resource.Type) error {
	return errors.Wrapf(
		validate.ErrValidation,
		"cannot be %s: no %s with no file has this key",
		id,
		t,
	)
}

// needsDevice reports whether c is the file of a found device that has no record. An
// apply cannot make one, because only a scan knows all of its fields. c can be nil.
func (c *match) needsDevice() bool {
	return c != nil && c.target != nil && c.core == nil &&
		hardware.IsFound(c.target.typ)
}

// matchDevices makes each device that a pick names the record of its file, and sets the
// devices that each other file of a found device with no record can be.
func (w *unitApply) matchDevices(m *matcher) error {
	picks := lo.Filter(w.request.Picks, func(p impact.UnitPick, _ int) bool {
		return p.Device != nil
	})
	waiting := lo.Filter(m.matches, func(c *match, _ int) bool {
		return c.needsDevice()
	})
	if len(picks) == 0 && len(waiting) == 0 {
		return nil
	}
	free, err := w.freeDevices(m, waiting)
	if err != nil {
		return err
	}
	var wrong []error
	for _, p := range picks {
		wrong = append(wrong, m.pickDevice(p, free))
	}
	if err = errors.Join(wrong...); err != nil {
		return err
	}
	left := slices.SortedFunc(maps.Values(free), func(a, b *unitRecord) int {
		return cmp.Or(cmp.Compare(a.path, b.path), a.id.Compare(b.id))
	})
	for _, c := range waiting {
		if c.needsDevice() {
			c.devices = lo.Filter(left, func(r *unitRecord, _ int) bool {
				return r.typ == c.target.typ
			})
		}
	}
	return nil
}

// freeDevices returns the devices of the types of waiting that a file can still be:
// those of the unit with no file, and the global ones that the subject can read.
func (w *unitApply) freeDevices(
	m *matcher,
	waiting []*match,
) (map[resource.ID]*unitRecord, error) {
	free := make(map[resource.ID]*unitRecord)
	types := lo.Uniq(lo.Map(waiting, func(c *match, _ int) resource.Type {
		return c.target.typ
	}))
	for _, r := range m.unfiled {
		if slices.Contains(types, r.typ) {
			free[r.id] = r
		}
	}
	if w.owner.IsZero() || len(types) == 0 {
		return free, nil
	}
	global := &Tree{
		export: w.stored.export, recs: w.stored.recs.in(resource.ID{}),
	}
	devices, err := global.devices(types...)
	if err != nil {
		return nil, err
	}
	for _, r := range devices {
		free[r.id] = r
	}
	return free, nil
}

// devices returns the devices of types in the unit of t that the subject can read,
// sorted by path.
func (t *Tree) devices(types ...resource.Type) ([]*unitRecord, error) {
	files, err := t.Files(types...)
	if err != nil {
		return nil, err
	}
	var out []*unitRecord
	for _, f := range files {
		// The file of a folder holds no device.
		if len(f.Records) == 0 {
			continue
		}
		stored, _, err := t.recs.get(f.Records[0])
		if err != nil {
			return nil, err
		}
		if !stored.readable {
			continue
		}
		text, err := encode(f.Envelope)
		if err != nil {
			return nil, err
		}
		r, err := newUnitRecord(unitFiles{}, fileRecord{
			text: text,
			file: f.Path,
			typ:  stored.ID.Type,
			folders: lo.Map(stored.folders, func(in resource.Resource, _ int) string {
				return in.Name
			}),
			env: f.Envelope,
		})
		if err != nil {
			return nil, err
		}
		r.id = stored.ID
		out = append(out, r)
	}
	return out, nil
}

// pickDevice makes the device of p the record of the file of p, and takes it from free.
// It does nothing when the file has that device already. It returns a validation error
// when the file is not that of a found device with no record, when p also leaves the
// file out, and when the file cannot be the device.
func (m *matcher) pickDevice(
	p impact.UnitPick,
	free map[resource.ID]*unitRecord,
) error {
	c, err := m.at(p.Path)
	if err != nil {
		return err
	}
	if c.core != nil && c.core.id == *p.Device {
		return nil
	}
	if !c.needsDevice() {
		return c.target.at(errors.Wrap(
			validate.ErrValidation, "needs no device",
		))
	}
	if p.Choice != nil && *p.Choice == impact.UnitChoiceKeep {
		return c.target.at(errDeviceAndKeep)
	}
	r := free[*p.Device]
	if r == nil || r.typ != c.target.typ {
		return c.target.at(notFree(*p.Device, c.target.typ))
	}
	delete(free, r.id)
	// A global device can have the name of one in the unit.
	if at := r.place(); m.unfiled[at] == r {
		delete(m.unfiled, at)
	}
	c.core, c.device = r, true
	return nil
}

// waitForDevices leaves out l, the line of a record with a file, when the file names a
// device that the apply leaves out. It applies l by default when the file names a
// device that an earlier apply left out and that this one brings, since the earlier one
// left out the change of the record too. waitForDevices returns a validation error when
// a person picked the apply of a record that it leaves out. Call it for the devices
// first.
func (w *unitApply) waitForDevices(l *unitLine) error {
	if l.target == nil {
		return nil
	}
	if resource.IsDevice(l.Type) {
		if l.core == nil || l.device {
			w.fresh[nameOf(l.target)] = l
		}
		return nil
	}
	if len(w.fresh) == 0 {
		return nil
	}
	arrived, err := w.findDevices(l)
	if err != nil {
		return l.target.at(err)
	}
	pick := w.picks[l.Path].Choice
	if len(l.WaitsFor) == 0 {
		if !arrived || pick != nil || l.base == nil {
			return nil
		}
		if l.Side == impact.UnitSideCore {
			// A person can have changed or deleted the record since.
			l.Side = impact.UnitSideBoth
		}
		l.Choice = new(impact.UnitChoiceApply)
		return nil
	}
	if pick != nil && *pick == impact.UnitChoiceApply {
		return l.target.at(errors.Wrapf(
			validate.ErrValidation,
			"uses the device of %s, which the apply leaves out",
			l.WaitsFor[0],
		))
	}
	l.Choice = new(impact.UnitChoiceKeep)
	if l.core == nil {
		w.fresh[nameOf(l.target)] = l
	}
	return nil
}

// findDevices sets the devices that l waits for, and reports whether the file of l
// names a device that an earlier apply left out and that this one brings.
func (w *unitApply) findDevices(l *unitLine) (arrived bool, err error) {
	if l.Type == resource.TypeProject || l.Type == resource.TypeRetentionRule {
		return false, nil
	}
	format, err := w.services.ImEx.Format(l.target.env)
	if err != nil {
		return false, err
	}
	links := slices.DeleteFunc(recordLinks(format), func(link imex.Link) bool {
		return !resource.IsDevice(link.Type)
	})
	if len(links) == 0 {
		return false, nil
	}
	_, err = l.target.env.MapLinks(links, func(
		link imex.Link,
		_ []string,
		name imex.Name,
	) (imex.Name, bool, error) {
		device, ok := w.fresh[named{typ: link.Type, path: name.Text}]
		if ok && device.applies() {
			arrived = arrived || device.base != nil
		} else if ok {
			l.WaitsFor = append(l.WaitsFor, device.Path)
		}
		return name, true, nil
	})
	if err != nil {
		return false, err
	}
	l.WaitsFor = lo.Uniq(l.WaitsFor)
	return arrived, nil
}
