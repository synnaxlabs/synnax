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
	"context"
	"encoding/json/v2"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/arc/folder"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// leaveFunc takes a link of the record of a file that names no record, by its type, its
// path in the file, and its text. The writer leaves the link out when leaveFunc returns
// true, and else refuses the file.
type leaveFunc func(
	rec fileRecord,
	t resource.Type,
	at []string,
	name imex.Name,
) (bool, error)

type writerOptions struct {
	// project is the project of the records, or nil for the global records.
	project *project.Key
	// rack is the rack of the task of each new Arc. When it is zero, no new Arc has a
	// task.
	rack resource.ID
	// freeNames gives a new record or folder a free name when another one holds its
	// name. A folder of channels keeps its name, since text names the channels in it.
	freeNames bool
	// retrievable reports whether the subject can retrieve a stored record. A file can
	// name only such records and those that the writer made. Nil means every record.
	retrievable func(resource.ID) bool
	// allows reports whether the subject can do action to the record with id.
	allows func(action access.Action, id resource.ID) bool
	// leave takes each link that names no record. Nil refuses each one.
	leave leaveFunc
	// change returns env, the file of rec with a key in each link, with the changes
	// that the writer makes to a new record. Nil changes nothing.
	change func(
		rec fileRecord,
		env imex.Envelope,
		format imex.Format,
	) (imex.Envelope, error)
}

// writer writes records of files of one unit in one transaction, in folders that it
// makes when they are not there yet.
type writer struct {
	cfg  CopierConfig
	ctx  context.Context
	tx   gorp.Tx
	opts writerOptions
	// owner is the project of the records, or the zero ID.
	owner resource.ID
	recs  *records
	imp   *Import
	// made holds the project and each new record and folder.
	made set.Set[resource.ID]
	// folders holds each folder of the unit by its scope and path, for each scope of
	// listed.
	folders map[string]resource.ID
	listed  set.Set[resource.Type]
	// halves are the records that write wrote without a link, for complete.
	halves []half
	// left are the links that link left out of the last record, by the last segment of
	// their path. No two links of a device to a secret or a certificate share one.
	left set.Set[string]
}

// half is a record that has no link yet to another record of its type.
type half struct {
	rec fileRecord
	id  resource.ID
}

func newWriter(
	ctx context.Context,
	tx gorp.Tx,
	cfg CopierConfig,
	opts writerOptions,
) *writer {
	w := &writer{
		cfg:     cfg,
		ctx:     ctx,
		tx:      tx,
		opts:    opts,
		made:    make(set.Set[resource.ID]),
		folders: make(map[string]resource.ID),
		listed:  make(set.Set[resource.Type]),
	}
	var key project.Key
	if opts.project != nil {
		key = *opts.project
		w.owner = project.ResourceID(key)
		w.made.Add(w.owner)
	}
	w.recs = newRecords(ctx, tx, cfg.Resource, w.readable, w.owner)
	w.imp = NewImport(ctx, cfg.ImEx, cfg.Channel, tx, key, func(id resource.ID) bool {
		return !w.recs.gone.Contains(id) && w.readable(id)
	})
	return w
}

// readable reports whether a file can name the record id.
func (w *writer) readable(id resource.ID) bool {
	return w.made.Contains(id) || w.opts.retrievable == nil || w.opts.retrievable(id)
}

// write writes rec in place of the stored record, or as a new record when stored is
// nil. The record gets the name and the folder of rec. An update keeps what an export
// leaves out. write leaves out each link to a record of the type of rec, since that
// record may not be there yet: call complete once each record of the type is written. A
// file from before trees goes to its importer as it is.
func (w *writer) write(rec fileRecord, stored *resource.ID) (resource.ID, error) {
	w.left = nil
	env, format, err := w.read(rec)
	if err != nil {
		return resource.ID{}, err
	}
	whole := true
	if !beforeTrees(env) {
		if env, whole, err = w.linkOthers(rec, env, format); err != nil {
			return resource.ID{}, err
		}
	}
	if stored == nil && w.opts.change != nil {
		if env, err = w.opts.change(rec, env, format); err != nil {
			return resource.ID{}, err
		}
	}
	id, err := w.put(rec, env, stored)
	if err != nil {
		return resource.ID{}, err
	}
	if stored == nil {
		w.made.Add(id)
	}
	if !whole {
		w.halves = append(w.halves, half{rec: rec, id: id})
	}
	return id, nil
}

// linkOthers returns env, the file of rec, with the key of a record in each of its
// links, and without each link to a record of the type of rec. whole is false when it
// leaves one out.
func (w *writer) linkOthers(
	rec fileRecord,
	env imex.Envelope,
	format imex.Format,
) (linked imex.Envelope, whole bool, err error) {
	whole = true
	if env, err = env.MapLinks(recordLinks(format), func(
		l imex.Link,
		_ []string,
		name imex.Name,
	) (imex.Name, bool, error) {
		own := isOwn(rec, l.Type, name)
		whole = whole && !own
		return name, !own, nil
	}); err != nil {
		return imex.Envelope{}, false, err
	}
	linked, err = w.link(rec, env, format, w.opts.leave)
	return linked, whole, err
}

// isOwn reports whether a link of rec to the record of type t that name names is one
// that write leaves for complete.
func isOwn(rec fileRecord, t resource.Type, name imex.Name) bool {
	return t == rec.typ && name.Project == ""
}

// complete writes the links that write left out of the records of type t.
func (w *writer) complete(t resource.Type) error {
	w.recs.forget(t)
	var wrong []error
	for _, h := range w.halves {
		err := w.completeOne(h)
		if err != nil && !errors.Is(err, validate.ErrValidation) {
			return h.rec.at(err)
		}
		if err != nil {
			wrong = append(wrong, h.rec.at(err))
		}
	}
	w.halves = nil
	return errors.Join(wrong...)
}

// leaveAgain returns the leave option for a record that write wrote before. It leaves
// out each link that write left out, and does not pass it to the option again.
func (w *writer) leaveAgain() leaveFunc {
	if w.opts.leave == nil {
		return nil
	}
	return func(
		rec fileRecord,
		t resource.Type,
		at []string,
		name imex.Name,
	) (bool, error) {
		if !isOwn(rec, t, name) {
			return true, nil
		}
		return w.opts.leave(rec, t, at, name)
	}
}

func (w *writer) completeOne(h half) error {
	env, err := w.open(h.rec, w.leaveAgain())
	if err != nil {
		return err
	}
	stored, _, err := w.recs.get(h.id)
	if err != nil {
		return err
	}
	// A new record has another name than its file when freeNames gave it one.
	env.Name = stored.Name
	_, err = w.put(h.rec, env, &h.id)
	return err
}

// put writes env, the file of rec with a key in each link, to the stored record, or to
// a new one when stored is nil.
func (w *writer) put(
	rec fileRecord,
	env imex.Envelope,
	stored *resource.ID,
) (resource.ID, error) {
	if stored != nil {
		var err error
		if env, err = keepLeftOut(
			w.ctx, w.cfg.ImEx, w.cfg.Channel, w.tx, w.recs, *stored, env, w.left,
		); err != nil {
			return resource.ID{}, err
		}
	}
	opts, err := w.options(rec, stored)
	if err != nil {
		return resource.ID{}, err
	}
	write, err := w.decode(rec, env)
	if err != nil {
		return resource.ID{}, err
	}
	return write(w.ctx, w.tx, opts)
}

// decode decodes env, the file of rec with its links resolved. It also refuses a path
// of no channel in a link that the format does not name, such as in a graph Arc.
func (w *writer) decode(rec fileRecord, env imex.Envelope) (imex.Write, error) {
	write, err := w.imp.Decode(env, rec.file)
	if missing := w.imp.links.TakeErr(); err == nil {
		err = missing
	}
	if err != nil {
		return nil, err
	}
	return write, nil
}

// options returns the options of the write of rec to the stored record, or to a new one
// when stored is nil. It makes each folder of rec that is not there yet.
func (w *writer) options(
	rec fileRecord,
	stored *resource.ID,
) (imex.ImportOptions, error) {
	opts := imex.ImportOptions{
		Parent:        w.owner,
		Tree:          true,
		Rack:          w.opts.rack,
		RenameIfTaken: w.opts.freeNames,
		Record:        stored,
		Retrievable:   w.readable,
		Allows:        w.opts.allows,
	}
	if err := w.place(rec, &opts); err != nil {
		return imex.ImportOptions{}, err
	}
	return opts, nil
}

// partsOf returns the part of each of recs that has one.
func partsOf(recs []fileRecord) []fileRecord {
	return lo.FilterMap(recs, func(r fileRecord, _ int) (fileRecord, bool) {
		return lo.FromPtr(r.part), r.part != nil
	})
}

// checkChannels returns a validation error that names each channel link of recs, and of
// their parts, whose path matches no channel.
func (w *writer) checkChannels(recs []fileRecord) error {
	var wrong []error
	for _, rec := range slices.Concat(recs, partsOf(recs)) {
		format, err := w.cfg.ImEx.Format(rec.env)
		if err != nil {
			return rec.at(err)
		}
		links := slices.DeleteFunc(slices.Clone(format.Links), func(l imex.Link) bool {
			return l.Type != resource.TypeChannel
		})
		if _, err = rec.env.MapLinks(links, func(
			_ imex.Link,
			at []string,
			name imex.Name,
		) (imex.Name, bool, error) {
			text, err := json.Marshal(name.Text)
			if err != nil {
				return name, true, err
			}
			var key channel.Key
			err = json.Unmarshal(text, &key, w.imp.options)
			if err == nil && key == 0 {
				wrong = append(wrong, rec.at(validate.PathedError(errors.Wrapf(
					validate.ErrValidation, "no channel is at %q", name.Text,
				), at...)))
			}
			return name, true, err
		}); err != nil {
			return rec.at(err)
		}
	}
	return errors.Join(wrong...)
}

// calculationOrder returns the indexes of the calculations calcs in the order to write
// them: each one after those that it reads.
func (w *writer) calculationOrder(calcs []fileRecord) ([]int, error) {
	files := make([]calculation.ImportFile, len(calcs))
	for i, rec := range calcs {
		opts, err := w.options(rec, nil)
		if err != nil {
			return nil, err
		}
		files[i] = calculation.ImportFile{
			Envelope: rec.env.WithDecodeOptions(w.imp.options), Options: opts,
		}
	}
	return w.cfg.Calculation.ImportOrder(w.ctx, w.tx, files)
}

// open returns the envelope of rec with the key of a record in each of its links, less
// those that leave leaves out.
func (w *writer) open(rec fileRecord, leave leaveFunc) (imex.Envelope, error) {
	env, format, err := w.read(rec)
	if err != nil {
		return imex.Envelope{}, err
	}
	return w.link(rec, env, format, leave)
}

// read returns the file of rec as its importer takes it, and its format.
func (w *writer) read(rec fileRecord) (imex.Envelope, imex.Format, error) {
	format, err := w.cfg.ImEx.Format(rec.env)
	if err != nil {
		return imex.Envelope{}, imex.Format{}, err
	}
	env, err := putText(rec.env, format, rec.beside)
	return env, format, err
}

// link returns env, the file of rec, with the key of a record in each of its links,
// less those that leave leaves out.
func (w *writer) link(
	rec fileRecord,
	env imex.Envelope,
	format imex.Format,
	leave leaveFunc,
) (imex.Envelope, error) {
	w.left = make(set.Set[string])
	env, err := resolveLinks(env, recordLinks(format), w.recs, func(
		l imex.Link,
		at []string,
		name imex.Name,
	) (bool, error) {
		if leave == nil {
			return false, nil
		}
		left, err := leave(rec, l.Type, at, name)
		if left && !l.Item {
			// An item with no link is not in the file, so an update keeps none.
			w.left.Add(l.Path)
		}
		return left, err
	})
	if err != nil || rec.typ != resource.TypeArc || !w.opts.rack.IsZero() {
		return env, err
	}
	return withoutTask(rec, env, leave)
}

// withoutTask returns env, the file of the Arc of rec, without the settings of its
// task, which needs a rack, when leave leaves it out.
func withoutTask(
	rec fileRecord,
	env imex.Envelope,
	leave leaveFunc,
) (imex.Envelope, error) {
	var body struct {
		Task *struct{} `json:"task"`
	}
	if err := json.Unmarshal([]byte(rec.text), &body); err != nil {
		return imex.Envelope{}, err
	}
	if body.Task == nil || leave == nil {
		return env, nil
	}
	left, err := leave(rec, resource.TypeRack, []string{"task"}, imex.Name{})
	if err != nil || !left {
		return env, err
	}
	return env.WithoutFields("task")
}

// place sets the folder of rec in opts. It makes each folder that is not there yet.
func (w *writer) place(rec fileRecord, opts *imex.ImportOptions) error {
	if len(rec.folders) == 0 {
		return nil
	}
	if resource.IsDevice(rec.typ) {
		in, err := w.deviceGroup(rec.folders, opts)
		opts.Group = in
		return err
	}
	if rec.typ == resource.TypeArc {
		in, err := w.directory(rec.folders)
		opts.Folder = in
		return err
	}
	scope := folderScope(rec.typ)
	if scope == "" {
		return errors.Wrapf(
			validate.ErrValidation, "a %s cannot be in a folder", rec.typ,
		)
	}
	in, err := w.group(scope, rec.folders)
	if err != nil {
		return err
	}
	key, err := group.KeyFromResourceID(in)
	opts.Group = &key
	return err
}

// group returns the group of scope at the path names, or the owner when names is empty.
func (w *writer) group(scope resource.Type, names []string) (resource.ID, error) {
	if len(names) == 0 {
		return w.owner, nil
	}
	return w.folder(scope, names, func(name string) (resource.ID, error) {
		parent, err := w.group(scope, names[:len(names)-1])
		if err != nil {
			return resource.ID{}, err
		}
		g := group.Group{Name: name, Scope: scope}
		if scope == resource.TypeChannel {
			g.Handle = name
		}
		if !parent.IsZero() {
			g.Parent = &parent
		}
		err = w.cfg.Group.NewWriter(w.tx).
			WithRenameIfTaken(w.opts.freeNames && scope != resource.TypeChannel).
			Create(w.ctx, &g)
		if err != nil {
			if scope == resource.TypeChannel {
				err = channel.InFile(err)
			}
			return resource.ID{}, err
		}
		return g.ResourceID(), nil
	})
}

// deviceGroup returns the group at the path names below the rack of the device that an
// import with opts writes. It makes each group that is not there yet. It returns nil
// for a new device with no rack, which its importer refuses.
func (w *writer) deviceGroup(
	names []string,
	opts *imex.ImportOptions,
) (*group.Key, error) {
	in := opts.Rack
	if opts.Record != nil {
		stored, _, err := w.recs.get(*opts.Record)
		if err != nil {
			return nil, err
		}
		in = stored.rack
	}
	if in.IsZero() {
		return nil, nil
	}
	var g group.Group
	for _, name := range names {
		err := w.cfg.Group.NewRetrieve().
			Where(group.And(
				group.MatchScopes(resource.TypeDevice),
				group.MatchParents(in),
				group.MatchNames(name),
			)).
			Entry(&g).
			Exec(w.ctx, w.tx)
		if errors.Is(err, query.ErrNotFound) {
			g = group.Group{Name: name, Scope: resource.TypeDevice, Parent: new(in)}
			if err = w.cfg.Group.NewWriter(w.tx).Create(w.ctx, &g); err == nil {
				w.made.Add(g.ResourceID())
			}
		}
		if err != nil {
			return nil, err
		}
		in = g.ResourceID()
	}
	return &g.Key, nil
}

// directory returns the Arc folder at the path names, or the root folder when
// names is empty.
func (w *writer) directory(names []string) (resource.ID, error) {
	if len(names) == 0 {
		var root folder.Folder
		err := w.cfg.Arc.NewFolderRetrieve().
			Where(folder.MatchNested(false)).
			Entry(&root).
			Exec(w.ctx, w.tx)
		if err != nil {
			return resource.ID{}, err
		}
		return root.ResourceID(), nil
	}
	return w.folder(resource.TypeArc, names, func(name string) (resource.ID, error) {
		in, err := w.directory(names[:len(names)-1])
		if err != nil {
			return resource.ID{}, err
		}
		parent, err := folder.KeyFromResourceID(in)
		if err != nil {
			return resource.ID{}, err
		}
		d := folder.Folder{Name: name, Project: w.opts.project}
		err = w.cfg.Arc.NewWriter(w.tx).CreateFolder(w.ctx, &d, parent)
		if err != nil {
			return resource.ID{}, err
		}
		return d.ResourceID(), nil
	})
}

func folderKey(scope resource.Type, names []string) string {
	return string(scope) + "/" + quoted(names)
}

// folder returns the folder of scope at the path names, which create makes with its
// name when it is not there yet.
func (w *writer) folder(
	scope resource.Type,
	names []string,
	create func(name string) (resource.ID, error),
) (resource.ID, error) {
	if err := w.list(scope); err != nil {
		return resource.ID{}, err
	}
	at := folderKey(scope, names)
	if id, ok := w.folders[at]; ok {
		return id, nil
	}
	id, err := create(names[len(names)-1])
	if err != nil {
		return resource.ID{}, err
	}
	w.folders[at] = id
	w.made.Add(id)
	return id, nil
}

// list adds each stored folder of scope in the unit to folders.
func (w *writer) list(scope resource.Type) error {
	if w.listed.Contains(scope) {
		return nil
	}
	w.listed.Add(scope)
	ids, err := w.foldersIn(scope)
	if err != nil {
		return err
	}
	for _, id := range ids {
		placed, err := w.recs.folder(id)
		if err != nil {
			return err
		}
		at, err := w.recs.locate(placed)
		if err != nil {
			return err
		}
		if at.project != w.owner {
			continue
		}
		names := make([]string, 0, len(at.folders)+1)
		for _, f := range at.folders {
			names = append(names, f.Name)
		}
		w.folders[folderKey(scope, append(names, at.Name))] = id
	}
	return nil
}

// foldersIn returns each stored folder of scope, but not the root folder of Arcs.
func (w *writer) foldersIn(scope resource.Type) ([]resource.ID, error) {
	if scope == resource.TypeArc {
		var all []folder.Folder
		err := w.cfg.Arc.NewFolderRetrieve().
			Where(folder.MatchNested(true)).
			Entries(&all).
			Exec(w.ctx, w.tx)
		return idsOf(all, folder.Folder.ResourceID), err
	}
	var all []group.Group
	err := w.cfg.Group.NewRetrieve().
		Where(group.MatchScopes(scope)).
		Entries(&all).
		Exec(w.ctx, w.tx)
	return idsOf(all, group.Group.ResourceID), err
}

func idsOf[T any](all []T, id func(T) resource.ID) []resource.ID {
	out := make([]resource.ID, len(all))
	for i, v := range all {
		out[i] = id(v)
	}
	return out
}
