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
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// withPicked returns files with the file of each of picks that holds one in place of
// its own.
func withPicked(files map[string]string, picks []impact.CopyPick) map[string]string {
	out := maps.Clone(files)
	for _, p := range picks {
		if _, ok := files[p.Path]; ok && p.File != nil {
			out[p.Path] = *p.File
		}
	}
	return out
}

// pickDevices keeps picks by their files. It returns a validation error for each second
// pick for one file, for each pick for a file that is not that of a device, and for
// each pick that changes a device and leaves it out.
func (f *ProjectFiles) pickDevices(picks []impact.CopyPick) error {
	devices := make(set.Set[string])
	for _, rec := range slices.Concat(f.carried, f.records) {
		if resource.IsDevice(rec.typ) {
			devices.Add(rec.file)
		}
	}
	f.picks = make(map[string]impact.UnitPick, len(picks))
	var wrong []error
	for _, p := range picks {
		if _, ok := f.picks[p.Path]; ok {
			wrong = append(wrong, errors.Wrapf(
				validate.ErrValidation, "%q has more than one pick", p.Path,
			))
		}
		f.picks[p.Path] = p.UnitPick
		if !devices.Contains(p.Path) {
			wrong = append(wrong, errors.Wrapf(
				validate.ErrValidation,
				"no file of a device is at %q, so a pick has no effect",
				p.Path,
			))
		}
		applies := p.Device != nil ||
			(p.Choice != nil && *p.Choice == impact.UnitChoiceApply)
		if !applies && (p.File != nil || p.Rack != nil) {
			wrong = append(wrong, errors.Wrapf(
				validate.ErrValidation,
				"the pick for %q changes the device and leaves it out, so it needs the "+
					"choice %q",
				p.Path,
				impact.UnitChoiceApply,
			))
		}
	}
	return errors.Join(wrong...)
}

// createDevices makes each of recs, files of devices of type t, that a person picked,
// and adds the line of each one.
func (w *copyWriter) createDevices(t resource.Type, recs []fileRecord) error {
	if len(recs) == 0 {
		return nil
	}
	if hardware.IsFound(t) {
		return w.matchFound(t, recs)
	}
	racks, err := w.racksFor(t)
	if err != nil {
		return err
	}
	var wrong []error
	for _, rec := range recs {
		err := w.createDevice(rec, racks)
		if err != nil && !errors.Is(err, validate.ErrValidation) {
			return rec.at(err)
		}
		if err != nil {
			wrong = append(wrong, rec.at(err))
		}
	}
	return errors.Join(wrong...)
}

// createDevice makes the device of rec, which a person set up, on one of racks when a
// person confirmed it.
func (w *copyWriter) createDevice(rec fileRecord, racks []rack.Rack) error {
	l, err := w.deviceLine(rec)
	if err != nil {
		return err
	}
	pick := w.picks[rec.file]
	if pick.Device != nil {
		return errors.Wrap(validate.ErrValidation, "needs no device")
	}
	if l.Choice = pick.Choice; l.Choice == nil {
		l.Choice = new(impact.UnitChoiceKeep)
	}
	if *l.Choice == impact.UnitChoiceKeep {
		l.Racks = rackKeys(racks)
		w.out.Lines = append(w.out.Lines, l)
		return nil
	}
	in, fits, err := chooseRack(rec.typ, racks, pick.Rack)
	if err != nil {
		return err
	}
	if l.Racks = fits; len(fits) > 0 {
		if w.strict {
			return errManyRacks
		}
		l.Choice = nil
	}
	w.opts.rack = in
	id, err := w.createOne(rec, nil)
	w.opts.rack = resource.ID{}
	if err != nil {
		return err
	}
	w.out.Records = append(w.out.Records, id)
	w.out.Lines = append(w.out.Lines, l)
	return nil
}

// matchFound writes each of recs, files of found devices of type t, to the global
// device that a person picked for it, and moves that device into the project.
func (w *copyWriter) matchFound(t resource.Type, recs []fileRecord) error {
	free, err := NewTree(
		w.ctx,
		w.cfg.ImEx,
		w.cfg.Channel,
		w.cfg.Resource,
		w.tx,
		w.opts.retrievable,
		resource.ID{},
	).devices(t)
	if err != nil {
		return err
	}
	free = slices.DeleteFunc(free, func(r *unitRecord) bool {
		return w.used.Contains(r.id)
	})
	var (
		waiting []impact.UnitLine
		wrong   []error
	)
	for _, rec := range recs {
		l, err := w.deviceLine(rec)
		if err != nil {
			return rec.at(err)
		}
		picked, err := foundPick(rec, w.picks[rec.file], free)
		if err != nil {
			wrong = append(wrong, rec.at(err))
			continue
		}
		if picked == nil {
			waiting = append(waiting, l)
			continue
		}
		free = lo.Without(free, picked)
		l.Change, l.Choice = impact.UnitChangeRename, new(impact.UnitChoiceApply)
		l.Record, l.From = &picked.id, &picked.path
		if l.Before, l.BeforeText, err = contents(picked.fileRecord); err != nil {
			return rec.at(err)
		}
		if _, err = w.createOne(rec, &picked.id); err != nil {
			if !errors.Is(err, validate.ErrValidation) {
				return rec.at(err)
			}
			wrong = append(wrong, rec.at(err))
			continue
		}
		w.out.Lines = append(w.out.Lines, l)
	}
	for _, l := range waiting {
		l.Devices = idsOf(free, func(r *unitRecord) resource.ID { return r.id })
		w.out.Lines = append(w.out.Lines, l)
	}
	return errors.Join(wrong...)
}

// foundPick returns the one of free that pick says the found device of rec is, or nil
// when the copy leaves the device out.
func foundPick(
	rec fileRecord,
	pick impact.UnitPick,
	free []*unitRecord,
) (*unitRecord, error) {
	apply := pick.Choice != nil && *pick.Choice == impact.UnitChoiceApply
	if pick.Device == nil {
		if apply {
			return nil, errNoDevice
		}
		return nil, nil
	}
	if pick.Choice != nil && !apply {
		return nil, errDeviceAndKeep
	}
	at := slices.IndexFunc(
		free,
		func(r *unitRecord) bool { return r.id == *pick.Device },
	)
	if at < 0 {
		return nil, notFree(*pick.Device, rec.typ)
	}
	return free[at], nil
}

// deviceLine returns the line of rec, the file of a device, that leaves it out.
func (w *copyWriter) deviceLine(rec fileRecord) (impact.UnitLine, error) {
	l, err := newCopyLine(rec)
	if err != nil {
		return impact.UnitLine{}, err
	}
	l.Choice = new(impact.UnitChoiceKeep)
	format, err := w.cfg.ImEx.Format(rec.env)
	if err != nil {
		return impact.UnitLine{}, err
	}
	if _, err = rec.env.MapLinks(recordLinks(format), func(
		link imex.Link,
		at []string,
		name imex.Name,
	) (imex.Name, bool, error) {
		found, err := w.recs.named(link.Type, name.Text)
		if err == nil && len(found) == 0 {
			l.Unmatched = append(l.Unmatched, impact.UnmatchedLink{
				Field: strings.Join(at, "."), Type: link.Type, Name: name.Text,
			})
		}
		return name, true, err
	}); err != nil {
		return impact.UnitLine{}, err
	}
	return l, nil
}

// listUnmatched lists the link of rec at at in the line of rec, which it adds when rec
// has none. createDevices lists those of a device.
func (w *copyWriter) listUnmatched(
	rec fileRecord,
	t resource.Type,
	at []string,
	name imex.Name,
) error {
	// Every copied Arc needs a deploy, so its rack is no missing record.
	if t == resource.TypeRack || resource.IsDevice(rec.typ) {
		return nil
	}
	path := rec.linePath()
	i := slices.IndexFunc(w.out.Lines, func(l impact.UnitLine) bool {
		return l.Path == path && l.Type == rec.typ
	})
	if i < 0 {
		l, err := newCopyLine(rec)
		if err != nil {
			return err
		}
		i, w.out.Lines = len(w.out.Lines), append(w.out.Lines, l)
	}
	w.out.Lines[i].Unmatched = append(w.out.Lines[i].Unmatched, impact.UnmatchedLink{
		Field: strings.Join(at, "."), Type: t, Name: name.Text,
	})
	return nil
}

// newCopyLine returns the line of rec, which makes its record.
func newCopyLine(rec fileRecord) (impact.UnitLine, error) {
	after, afterText, err := contents(rec)
	if err != nil {
		return impact.UnitLine{}, err
	}
	return impact.UnitLine{
		Path:      rec.linePath(),
		Type:      rec.typ,
		Change:    impact.UnitChangeCreate,
		Side:      impact.UnitSideFiles,
		Choice:    new(impact.UnitChoiceApply),
		After:     after,
		AfterText: afterText,
	}, nil
}

// sortLines sorts the lines of the copy by path.
func (w *copyWriter) sortLines() {
	slices.SortStableFunc(w.out.Lines, func(a, b impact.UnitLine) int {
		return cmp.Compare(a.Path, b.Path)
	})
	for i := range w.out.Lines {
		w.out.Lines[i] = withLists(w.out.Lines[i])
	}
}
