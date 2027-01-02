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
	"encoding/json/v2"
	"maps"
	"slices"
	"strconv"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/arc/drift"
	"github.com/synnaxlabs/synnax/pkg/service/arc/folder"
	taskversions "github.com/synnaxlabs/synnax/pkg/service/arc/task/versions"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/stamp"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// TaskType is the task type for tasks that execute an Arc module.
const TaskType = "arc"

// Writer is used to create, update, and delete arcs within Synnax. The writer executes
// all operations within the transaction provided to the Service.NewWriter method.
type Writer struct {
	tx         gorp.Tx
	root       folder.Key
	folders    *folder.Table
	reserved   set.Set[string]
	channels   *channel.Service
	tasks      *task.Service
	matchTasks func(arcs ...Key) task.Filter
	status     *status.Service
	table      *gorp.Table[Key, *Arc]
	drifts     *gorp.Table[drift.Key, *drift.Record]
	dispatcher actions.Dispatcher[Key, Action]
	sweeper    textSweeper
	written    *stamp.Set[Key]
	held       heldChannels
	resyncs    *unsynced
	deletes    *gorp.Attachment[Key]
	// folderDispatcher attaches the actions that change folders.
	folderDispatcher actions.Dispatcher[folder.Key, folder.Action]
	editedModules    *unsynced
	pathChanges      *gorp.Attachment[struct{}]
	// namesInErrors puts a used name in its error (WithNamesInErrors).
	namesInErrors bool
	rebuild       func(
		context.Context, gorp.Snapshot, *resolver.Lookups, Key,
	) (Build, error)
	hashModules func(
		context.Context, gorp.Snapshot, *project.Key, []string,
	) (map[string]string, error)
	now func() telem.TimeStamp
}

// WithDispatchKey returns a copy of the writer that stamps dispatchKey onto the
// broadcasts it emits, so the client that sent the write recognizes its own echo.
func (w Writer) WithDispatchKey(dispatchKey string) Writer {
	w.dispatcher = w.dispatcher.WithDispatchKey(dispatchKey)
	w.folderDispatcher = w.folderDispatcher.WithDispatchKey(dispatchKey)
	return w
}

// WithNamesInErrors returns a copy of the writer whose error for a used name holds the
// name. It is for a write from files, which shows no field with the name.
func (w Writer) WithNamesInErrors() Writer {
	w.namesInErrors = true
	return w
}

// Create creates the given Arc in the root folder. If the Arc does not have a key, a
// new key will be generated. If it has no handle, Create makes one from its name. It
// keeps the units of a, so the numbers of a restored or copied Arc mean what they
// meant. Create returns an error wrapping validate.ErrValidation when an Arc with the
// key exists, or when another entry of the root folder has the name or the handle.
func (w Writer) Create(ctx context.Context, a *Arc) error {
	return w.create(ctx, a, w.root)
}

// create creates a in the directory in, as Create does in the root. Below the root, a
// takes the project of the directory.
func (w Writer) create(ctx context.Context, a *Arc, in folder.Key) error {
	if a.Variant == nil {
		return errors.Wrap(
			validate.ErrValidation, "an Arc must be an automation or a module",
		)
	}
	b := a.Base()
	if b.Key == uuid.Nil() {
		b.Key = uuid.New()
	}
	// A decode defaults an omitted source, but an explicit null clears it.
	if b.Source.Variant == nil {
		return errors.Wrap(validate.ErrValidation, "source: required")
	}
	if len(b.Reads) > 0 || len(b.Writes) > 0 {
		return errors.Wrap(
			validate.ErrValidation,
			"reads and writes: set by the Core at each compile",
		)
	}
	if src, ok := b.Source.Variant.(TextSource); ok {
		b.Source.Variant = withDocument(src)
	}
	a.SetBase(b)
	if err := a.Validate(); err != nil {
		return err
	}
	module := a.Type() == TypeModule
	at, err := w.place(
		ctx, placement{}, placement{folder: in, project: b.Project},
	)
	if err != nil {
		return err
	}
	if b.Handle, err = w.createEntry(ctx, at, arcEntry(*a)); err != nil {
		return err
	}
	b.Folder, b.Project = &at.folder, at.project
	a.SetBase(b)
	if err := w.table.NewCreate().Exclusive().Entry(a).Exec(ctx, w.tx); err != nil {
		return err
	}
	if _, ok := b.Source.Variant.(TextSource); ok {
		w.moveStamps(b.Key)
	}
	if module {
		w.pathChanges.Add(w.tx, struct{}{})
	}
	w.resyncs.add(w.tx, b.Key)
	w.dispatcher.Attach(
		w.tx,
		b.Key,
		NewCreateAction(CreatePayload{Arc: *a}),
	)
	return nil
}

// withDocument returns src with a document of its raw text when it has no document, as
// a client or a file gives a text.
func withDocument(src TextSource) TextSource {
	if len(src.Text.Doc.Inserts) == 0 && src.Text.Raw != "" {
		src.Text.Doc = text.Create(src.Text.Raw)
	}
	return src
}

// CreateMany creates the given Arcs. It returns an error wrapping
// validate.ErrValidation when an Arc with one of their keys exists. The path of a
// validation error starts with the position of the refused Arc in arcs.
func (w Writer) CreateMany(ctx context.Context, arcs *[]Arc) error {
	for i := range *arcs {
		err := w.Create(ctx, &(*arcs)[i])
		if errors.Is(err, validate.ErrValidation) {
			return validate.PathedError(err, strconv.Itoa(i))
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// Delete deletes the Arcs with the given keys. If the Arc has child tasks, those tasks
// will also be deleted.
func (w Writer) Delete(ctx context.Context, keys ...Key) error {
	for _, key := range keys {
		if err := w.deleteChildTasks(ctx, key); err != nil {
			return err
		}
	}
	var deleted []Arc
	if err := gorp.BindValues(w.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Arc](keys...)).
		SkipMissingKeys(), &deleted).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	if err := w.table.NewDelete().
		Where(gorp.MatchKeys[Key, *Arc](keys...)).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	w.deletes.Add(w.tx, keys...)
	var (
		texts  []Key
		module bool
	)
	for _, a := range deleted {
		b := a.Base()
		if _, ok := b.Source.Variant.(TextSource); ok {
			texts = append(texts, b.Key)
		}
		module = module || a.Type() == TypeModule
	}
	if len(texts) > 0 {
		w.moveStamps(texts...)
	}
	if module {
		w.pathChanges.Add(w.tx, struct{}{})
	}
	return nil
}

func (w Writer) deleteChildTasks(ctx context.Context, key Key) error {
	taskKeys, err := retrieveTaskKeys(ctx, w.tasks, w.tx, w.matchTasks(key))
	if err != nil {
		return err
	}
	tw := w.tasks.NewWriter(w.tx)
	for _, taskKey := range taskKeys {
		if err := tw.Delete(ctx, taskKey, false); err != nil {
			return err
		}
	}
	return nil
}

func retrieveTaskKeys(
	ctx context.Context,
	tasks *task.Service,
	snap gorp.Snapshot,
	f task.Filter,
) ([]task.Key, error) {
	var matched []task.Task
	if err := tasks.NewRetrieve().
		Where(f).
		Entries(&matched).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	keys := make([]task.Key, len(matched))
	for i, t := range matched {
		keys[i] = t.Key
	}
	return keys, nil
}

// TaskUpdate holds the fields of an arc's task to change. A nil field stays as it is.
type TaskUpdate struct {
	// Rack binds the arc to the rack, creating its task or moving the existing one.
	Rack *rack.Key
	// Unbind removes the arc from its rack, deleting its task.
	Unbind bool
	// Performance sets how closely the task's runtime holds timer deadlines.
	Performance *taskversions.Performance
	// AutoStart sets whether the task starts when its Driver starts.
	AutoStart *bool
	// Build is the arc's compile from Service.Build or Service.BuildWithUnits.
	// UpdateTask compiles the arc in its transaction instead when Build is zero. When a
	// write changed what Build read, UpdateTask still uses Build and schedules a resync
	// that compiles it again.
	Build Build
}

// Validate returns an error wrapping validate.ErrValidation when Rack is zero, or when
// the update both unbinds the arc and sets a task field.
func (u TaskUpdate) Validate() error {
	v := validate.New()
	if u.Rack != nil {
		v.Ternary("rack", *u.Rack == 0, "must be a rack, not 0")
	}
	if u.Unbind {
		const msg = "must be empty when unbinding"
		v.Ternary("rack", u.Rack != nil, msg)
		v.Ternary("performance", u.Performance != nil, msg)
		v.Ternary("auto_start", u.AutoStart != nil, msg)
	}
	return v.Error()
}

// UpdateTask changes the task of the arc with the given key. It returns the task, or
// nil after an unbind. It returns an error wrapping validate.ErrValidation when the
// update fails Validate, when unbinding a running task, or when setting a task setting
// of an arc with no task.
func (w Writer) UpdateTask(
	ctx context.Context,
	key Key,
	update TaskUpdate,
) (*task.Task, error) {
	if err := update.Validate(); err != nil {
		return nil, err
	}
	existing, err := retrieveTaskKeys(ctx, w.tasks, w.tx, w.matchTasks(key))
	if err != nil {
		return nil, err
	}
	if update.Unbind {
		return nil, w.clearRack(ctx, existing)
	}
	a, err := w.retrieveBindable(ctx, key)
	if err != nil {
		return nil, err
	}
	tsk, cfg, err := w.updatedTask(ctx, existing, update)
	if err != nil {
		return nil, err
	}
	rec, err := w.record(ctx, tsk.Key)
	if err != nil {
		return nil, err
	}
	b, err := w.current(ctx, update.Build, key)
	if err != nil {
		return nil, err
	}
	var hashes drift.Hashes
	if cfg.Hash, hashes, err = w.hash(ctx, a, rec.Stored, b); err != nil {
		return nil, err
	}
	written, err := w.writeTask(ctx, a.Base(), tsk.Rack, existing, cfg)
	if err != nil {
		return nil, err
	}
	if err = w.syncUnits(ctx, a.Base(), b); err != nil {
		return nil, err
	}
	rec.Task = written.Key
	if err := w.writeRecord(ctx, tsk, rec, hashes); err != nil {
		return nil, err
	}
	return written, nil
}

// retrieveBindable returns the Arc with key, or an error when it is a module.
func (w Writer) retrieveBindable(ctx context.Context, key Key) (Arc, error) {
	var a Arc
	if err := gorp.BindValue(w.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Arc](key)), &a).
		Exec(ctx, w.tx); err != nil {
		return Arc{}, err
	}
	if a.Type() == TypeModule {
		return Arc{}, errors.Wrap(
			validate.ErrValidation, "a module cannot be bound to a rack",
		)
	}
	return a, nil
}

// updatedTask returns the task and config of an Arc with the existing tasks after
// applying update to them.
func (w Writer) updatedTask(
	ctx context.Context,
	existing []task.Key,
	update TaskUpdate,
) (tsk task.Task, cfg taskversions.Config, err error) {
	switch {
	case len(existing) > 0:
		if tsk, cfg, err = w.retrieveTask(ctx, existing[0]); err != nil {
			return task.Task{}, taskversions.Config{}, err
		}
	case update.Rack == nil:
		return task.Task{}, taskversions.Config{}, errors.Wrap(
			validate.ErrValidation,
			"cannot set the task settings of an arc with no rack",
		)
	default:
		cfg.SetDefaults()
	}
	if update.Rack != nil {
		tsk.Rack = new(*update.Rack)
	}
	if update.Performance != nil {
		cfg.Performance = *update.Performance
	}
	if update.AutoStart != nil {
		cfg.AutoStart = *update.AutoStart
	}
	return tsk, cfg, nil
}

// current returns b, or builds the Arc with key in w.tx when b is zero. When a lookup
// that b made gives another answer in w.tx, current schedules a resync of the Arc.
func (w Writer) current(ctx context.Context, b Build, key Key) (Build, error) {
	if b.lookups == nil {
		return w.rebuild(ctx, w.tx, &resolver.Lookups{}, key)
	}
	same, err := b.lookups.Unchanged(ctx, w.tx)
	if err != nil {
		return Build{}, err
	}
	// A compile here would hold the write lock. A write of a channel that the stored
	// lists do not hold schedules no resync of its own.
	if !same {
		w.resyncs.add(w.tx, key)
	}
	return b, nil
}

// hash returns the hash of a's compiled program in b and the hashes of its content. The
// program holds the code of every module a imports. An automation that does not compile
// hashes its text and the modules in previous, rehashed.
func (w Writer) hash(
	ctx context.Context,
	a Arc,
	previous drift.Hashes,
	b Build,
) (string, drift.Hashes, error) {
	text, err := Hash(a.Base())
	if err != nil {
		return "", drift.Hashes{}, err
	}
	if _, ok := a.Variant.(AutomationArc); !ok {
		return text, drift.Hashes{Text: text, Modules: previous.Modules}, nil
	}
	paths := slices.Collect(maps.Keys(previous.Modules))
	if b.err == nil {
		paths = b.loaded
	}
	modules, err := w.hashModules(ctx, w.tx, a.Base().Project, paths)
	if err != nil {
		return "", drift.Hashes{}, err
	}
	hashes := drift.Hashes{Text: text, Modules: modules}
	var hash string
	if b.err == nil {
		if hash, err = HashProgram(b.program); err == nil {
			hash, err = hashUnits(hash, b.units.later)
		}
	} else {
		hash, err = HashContent(hashes)
	}
	if err != nil {
		return "", drift.Hashes{}, err
	}
	return hash, hashes, nil
}

// sync stores the channel lists of b, a build of a's content, and drops the entries of
// its units that change nothing. It then rewrites an automation's task config or a
// module's compile status from b.
func (w Writer) sync(ctx context.Context, a Arc, b Build) error {
	if err := w.syncUnits(ctx, a.Base(), b); err != nil {
		return err
	}
	if module, ok := a.Variant.(ModuleArc); ok {
		return w.syncStatus(ctx, module, b)
	}
	return w.syncTask(ctx, a, b)
}

// syncUnits stores the channels that b found, as syncKeys does. It also drops the
// entries of units that b followed, and keeps one that a label added after the build.
func (w Writer) syncUnits(ctx context.Context, base Base, b Build) error {
	if err := w.syncKeys(ctx, base, b); err != nil || len(b.followed) == 0 {
		return err
	}
	return w.storeBase(ctx, base.Key, func(stored *Base) {
		stored.Units = lo.Without(stored.Units, b.followed...)
	})
}

// syncKeys stores the channels that b found as the lists of the Arc with base, without
// the units of the channels that it no longer uses. A build that failed changes
// nothing, and a build that found the same channels writes nothing.
func (w Writer) syncKeys(ctx context.Context, base Base, b Build) error {
	next := base
	if b.err == nil {
		next = w.withKeys(base, b.reads, b.writes)
	}
	if slices.Equal(base.Reads, next.Reads) &&
		slices.Equal(base.Writes, next.Writes) &&
		len(base.Units) == len(next.Units) {
		return nil
	}
	return w.storeKeys(ctx, base.Key, b.reads, b.writes)
}

// withKeys returns b with reads and writes as its channel lists, without the units of
// the channels that it then no longer holds.
func (w Writer) withKeys(b Base, reads, writes []channel.Key) Base {
	b.Reads, b.Writes = reads, writes
	b.Units = channel.UsedUnits(b.Units, w.held.all(b))
	return b
}

// storeKeys stores the Arc with key as withKeys returns it, and attaches the change as
// an action so that every cache sees it.
func (w Writer) storeKeys(
	ctx context.Context,
	key Key,
	reads, writes []channel.Key,
) error {
	return w.storeBase(ctx, key, func(b *Base) { *b = w.withKeys(*b, reads, writes) })
}

// storeBase changes what the Core keeps in the base of the Arc with key, and attaches
// the change as an action so that every cache sees it.
func (w Writer) storeBase(ctx context.Context, key Key, change func(*Base)) error {
	var synced Arc
	if err := w.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Arc](key)).
		Change(func(_ gorp.Context, a *Arc) *Arc {
			next := a.Base()
			change(&next)
			a.SetBase(next)
			synced = *a
			return a
		}).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	// No client action sets these fields, so every cache takes the Arc as a create.
	w.dispatcher.WithDispatchKey("").
		Attach(w.tx, key, NewCreateAction(CreatePayload{Arc: synced}))
	return nil
}

// dropUnseen removes from the channel lists of the Arc with base each channel that its
// project does not see. The lists only cache the last compile, but Gorp refuses a move
// that leaves a channel of the old project in them. The next compile fills them from
// the new project.
func (w Writer) dropUnseen(ctx context.Context, base Base) error {
	listed := slices.Concat(base.Reads, base.Writes)
	if len(listed) == 0 {
		return nil
	}
	var channels []channel.Channel
	if err := w.channels.NewRetrieve().
		Where(channel.MatchKeys(listed...)).
		SkipMissingKeys().
		Entries(&channels).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	unseen := set.New[channel.Key]()
	for _, ch := range channels {
		if !sees(base.Project, ch.Project) {
			unseen.Add(ch.Key())
		}
	}
	if len(unseen) == 0 {
		return nil
	}
	return w.storeKeys(
		ctx,
		base.Key,
		slices.DeleteFunc(slices.Clone(base.Reads), unseen.Contains),
		slices.DeleteFunc(slices.Clone(base.Writes), unseen.Contains),
	)
}

// syncStatus stores the result of b, the module's analysis, as its status.
func (w Writer) syncStatus(ctx context.Context, module ModuleArc, b Build) error {
	stat := Status{
		Owner:   new(ResourceID(module.Key)),
		Name:    module.Name,
		Variant: status.VariantSuccess,
		Message: "Compiled",
		Time:    w.now(),
	}
	if b.err != nil {
		stat.Variant = status.VariantError
		stat.Message = "Failed to compile"
		stat.Description = b.err.Error()
	}
	return w.status.NewWriter(w.tx).Set(ctx, &stat)
}

// writeTask creates the arc's task on rackKey with cfg, or applies the arc's name and
// project, rackKey when present, and cfg to the existing task, stamping the arc's key
// into cfg.
// cfg.Hash is the arc's compiled hash, so the task's config hash tracks the arc's
// content and the task drift mechanism reports arc content drift with no extra
// machinery.
func (w Writer) writeTask(
	ctx context.Context,
	a Base,
	rackKey *rack.Key,
	existing []task.Key,
	cfg taskversions.Config,
) (*task.Task, error) {
	cfg.ArcKey = a.Key
	b, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	var encoded msgpack.EncodedJSON
	if err := json.Unmarshal(b, &encoded); err != nil {
		return nil, err
	}
	tw := w.tasks.NewWriter(w.tx)
	if len(existing) == 0 {
		tsk := task.Task{
			Rack:    rackKey,
			Project: a.Project,
			Name:    a.Name,
			Type:    TaskType,
			Config:  encoded,
		}
		if err := tw.Create(ctx, &tsk); err != nil {
			return nil, err
		}
		return &tsk, nil
	}
	actions := []task.Action{
		task.NewSetAction(task.SetPayload{Path: []string{"name"}, Value: a.Name}),
		newTaskProjectAction(a.Project),
	}
	if rackKey != nil {
		actions = append(actions, task.NewSetAction(
			task.SetPayload{Path: []string{"rack"}, Value: *rackKey},
		))
	}
	actions = append(actions, task.NewSetAction(
		task.SetPayload{Path: []string{"config"}, Value: encoded},
	))
	if _, err = tw.Apply(ctx, existing[0], actions...); err != nil {
		return nil, err
	}
	tsk, _, err := w.retrieveTask(ctx, existing[0])
	if err != nil {
		return nil, err
	}
	return &tsk, nil
}

func newTaskProjectAction(p *project.Key) task.Action {
	return newProjectAction(
		p,
		func(s patch.Set) task.Action { return task.NewSetAction(task.SetPayload(s)) },
		func(r patch.Remove) task.Action {
			return task.NewRemoveAction(task.RemovePayload(r))
		},
	)
}

// moveTasks moves each task of the Arc a into the project of a.
func (w Writer) moveTasks(ctx context.Context, a Base) error {
	keys, err := retrieveTaskKeys(ctx, w.tasks, w.tx, w.matchTasks(a.Key))
	if err != nil {
		return err
	}
	tw := w.tasks.NewWriter(w.tx)
	for _, key := range keys {
		if _, err := tw.Apply(ctx, key, newTaskProjectAction(a.Project)); err != nil {
			return err
		}
	}
	return nil
}

// retrieveTask returns the task with the given key and its decoded config.
func (w Writer) retrieveTask(
	ctx context.Context,
	key task.Key,
) (task.Task, taskversions.Config, error) {
	var (
		tsk task.Task
		cfg taskversions.Config
	)
	if err := w.tasks.NewRetrieve().
		Where(task.MatchKeys(key)).
		Entry(&tsk).
		Exec(ctx, w.tx); err != nil {
		return tsk, cfg, err
	}
	err := tsk.Config.Unmarshal(&cfg)
	return tsk, cfg, err
}

// syncTask applies the arc's name, project, and compiled hash to the arc's task, and
// rewrites its drift record, when any of them differs. A no-op for arcs with no rack
// bound and for edits, like graph layout moves, that change none.
func (w Writer) syncTask(ctx context.Context, a Arc, built Build) error {
	b := a.Base()
	existing, err := retrieveTaskKeys(
		ctx, w.tasks, w.tx, w.matchTasks(b.Key),
	)
	if err != nil || len(existing) == 0 {
		return err
	}
	tsk, cfg, err := w.retrieveTask(ctx, existing[0])
	if err != nil {
		return err
	}
	rec, err := w.record(ctx, tsk.Key)
	if err != nil {
		return err
	}
	hash, hashes, err := w.hash(ctx, a, rec.Stored, built)
	if err != nil || (cfg.Hash == hash && tsk.Name == b.Name &&
		sameProject(tsk.Project, b.Project)) {
		return err
	}
	cfg.Hash = hash
	if _, err = w.writeTask(ctx, b, tsk.Rack, existing, cfg); err != nil {
		return err
	}
	return w.writeRecord(ctx, tsk, rec, hashes)
}

func (w Writer) clearRack(ctx context.Context, taskKeys []task.Key) error {
	for _, taskKey := range taskKeys {
		stat, ok, err := taskStatus(ctx, w.status, w.tx, taskKey)
		if err != nil {
			return err
		}
		if ok && stat.Details.Running {
			return errors.Wrap(
				validate.ErrValidation,
				"cannot clear the rack of a running arc; stop it first",
			)
		}
		if err := w.tasks.NewWriter(w.tx).Delete(ctx, taskKey, false); err != nil {
			return err
		}
	}
	return nil
}

// taskStatus returns the status in snap of the task with key, false when none.
func taskStatus(
	ctx context.Context,
	statuses *status.Service,
	snap gorp.Snapshot,
	key task.Key,
) (task.Status, bool, error) {
	var stat task.Status
	err := statuses.NewRetrieve[task.StatusDetails]().
		Where(status.MatchOwners[task.StatusDetails](task.ResourceID(key))).
		Entry(&stat).
		Exec(ctx, snap)
	if errors.Is(err, query.ErrNotFound) {
		return stat, false, nil
	}
	return stat, err == nil, err
}
