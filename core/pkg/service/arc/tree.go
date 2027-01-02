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
	"encoding/json/jsontext"
	"encoding/json/v2"
	"maps"
	"slices"
	"strconv"

	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/graph"
	arctext "github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc/folder"
	taskversions "github.com/synnaxlabs/synnax/pkg/service/arc/task/versions"
	"github.com/synnaxlabs/synnax/pkg/service/arc/versions"
	channelversions "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v3"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/jsonschema"
	"github.com/synnaxlabs/x/validate"
)

// textFile describes the source text that a tree keeps beside the file of an Arc.
var textFile = imex.TextFile{
	Extension: ".arc",
	Path:      "source.text.raw",
	Union:     "source.mode",
	Variant:   string(ModeText),
}

// taskField is the field of an Arc file that holds the settings of the Arc's task.
const taskField = "task"

// taskSettings are the settings of the task of an Arc that its file holds. The task has
// no file of its own.
type taskSettings struct {
	AutoStart   bool                     `json:"auto_start"`
	Performance taskversions.Performance `json:"performance"`
}

// taskSchema returns the schema of taskSettings.
func taskSchema() *jsonschema.Schema {
	return &jsonschema.Schema{
		Description: "task holds the settings of the task that runs the Arc. An Arc " +
			"with no task has none.",
		Types: jsonschema.Types{jsonschema.TypeObject},
		Properties: map[string]*jsonschema.Schema{
			"auto_start": {
				Description: "auto_start starts the task when the Driver starts.",
				Types:       jsonschema.Types{jsonschema.TypeBoolean},
				Default:     jsontext.Value("false"),
			},
			"performance": {
				Description: "performance sets how closely the runtime holds timer " +
					"deadlines.",
				Ref: jsonschema.DefRef("arc_task.Performance"),
				Default: jsontext.Value(
					strconv.Quote(string(taskversions.PerformanceAuto)),
				),
			},
		},
		AdditionalProperties: &jsonschema.Schema{Never: true},
	}
}

// UnmarshalJSON fills in the default of each setting that the file leaves out.
func (t *taskSettings) UnmarshalJSON(b []byte) error {
	type plain taskSettings
	t.Performance = taskversions.PerformanceAuto
	return json.Unmarshal(b, (*plain)(t))
}

// treeFields are the fields of a file of a tree that Decode reads as the file holds
// them.
type treeFields struct {
	Source struct {
		Text struct {
			Raw string `json:"raw"`
		} `json:"text"`
	} `json:"source"`
	// Task is nil for an Arc with no task.
	Task *taskSettings `json:"task"`
	// units are the units that the file names, or nil when it has no list of them.
	units []channelversions.FileUnit
	// old is true for a file older than versions.PathVersion, from before channels had
	// units.
	old bool
}

// setText gives b the text of the file as the file holds it, when b holds a text.
func (f treeFields) setText(b *Base) {
	if b.Source.Mode() == ModeText {
		b.Source.Variant = TextSource{
			Text: arctext.Text{Raw: f.Source.Text.Raw},
		}
	}
}

// validate returns a path-scoped validation error for a setting that no task of an Arc
// of type t can hold.
func (f treeFields) validate(t Type) error {
	if f.Task == nil {
		return nil
	}
	if t == TypeModule {
		return validate.PathedError(errors.Wrap(
			validate.ErrValidation, "a module has no task",
		), taskField)
	}
	if !f.Task.Performance.IsValid() {
		return validate.PathedError(errors.Wrapf(
			validate.ErrValidation, "unknown performance %q", f.Task.Performance,
		), taskField, "performance")
	}
	return nil
}

// settingsOf returns the settings of the task of the Arc with key in snap, or nil when
// it has none.
func (s *Service) settingsOf(
	ctx context.Context,
	snap gorp.Snapshot,
	key Key,
) (*taskSettings, error) {
	var tasks []task.Task
	if err := s.cfg.Task.NewRetrieve().
		Where(s.cfg.MatchTasks(key)).
		Entries(&tasks).
		Exec(ctx, snap); err != nil || len(tasks) == 0 {
		return nil, err
	}
	var cfg taskversions.Config
	if err := tasks[0].Config.Unmarshal(&cfg); err != nil {
		return nil, err
	}
	return &taskSettings{AutoStart: cfg.AutoStart, Performance: cfg.Performance}, nil
}

// writeOldTree is writeTree for a, the converted Arc of an old file with fields. An Arc
// that opts.Record names keeps its task.
func (s *Service) writeOldTree(
	ctx context.Context,
	tx gorp.Tx,
	a Arc,
	fields treeFields,
	opts imex.ImportOptions,
) (resource.ID, error) {
	if b := a.Base(); b.Source.Mode() == ModeText {
		fields.Source.Text.Raw = Texts(a.Type(), b.Source)[0].Text
	}
	if opts.Record != nil {
		key, err := resource.ParseUUIDKey(*opts.Record)
		if err != nil {
			return resource.ID{}, err
		}
		if fields.Task, err = s.settingsOf(ctx, tx, key); err != nil {
			return resource.ID{}, err
		}
	}
	return s.writeTree(ctx, tx, a, fields, opts)
}

// writeTree writes a, the Arc of a file of a tree with fields. It makes a new Arc in
// the project and the directory of opts, or changes the Arc opts.Record and moves it
// to that directory. The text of the Arc becomes the text of the file with no change,
// so the next export gives the same file.
func (s *Service) writeTree(
	ctx context.Context,
	tx gorp.Tx,
	a Arc,
	fields treeFields,
	opts imex.ImportOptions,
) (resource.ID, error) {
	b := a.Base()
	fields.setText(&b)
	var err error
	if b.Project, err = project.SharedOwner(opts.Parent, opts.Tree); err != nil {
		return resource.ID{}, err
	}
	w := s.NewWriter(tx).WithNamesInErrors()
	in, err := folderOf(opts, w.root)
	if err != nil {
		return resource.ID{}, err
	}
	b.Folder = &in
	if opts.Record == nil {
		a.SetBase(b)
		b.Key, err = s.createOfFile(ctx, w, a, in, fields)
	} else if b.Key, err = resource.ParseUUIDKey(*opts.Record); err == nil {
		err = s.replace(ctx, w, b, fields)
	}
	if err != nil {
		return resource.ID{}, err
	}
	stored, err := s.settingsOf(ctx, tx, b.Key)
	if err != nil {
		return resource.ID{}, err
	}
	if err = w.setTask(ctx, b.Key, stored, fields.Task, opts.Rack); err != nil {
		return resource.ID{}, err
	}
	return ResourceID(b.Key), nil
}

// createOfFile creates a, the Arc of a file with fields, in the directory in, and
// returns its key.
func (s *Service) createOfFile(
	ctx context.Context,
	w Writer,
	a Arc,
	in folder.Key,
	fields treeFields,
) (Key, error) {
	b := a.Base()
	var err error
	if b.Units, err = s.unitsOfFile(ctx, w.tx, a, fields, nil); err != nil {
		return Key{}, err
	}
	a.SetBase(b)
	if err = w.create(ctx, &a, in); err != nil {
		return Key{}, err
	}
	return a.Base().Key, nil
}

// folderOf returns the key of the directory of opts, or root when they name none.
func folderOf(opts imex.ImportOptions, root folder.Key) (folder.Key, error) {
	if opts.Folder.IsZero() {
		return root, nil
	}
	key, err := folder.KeyFromResourceID(opts.Folder)
	if err != nil {
		return folder.Key{}, validate.PathedError(err, "folder")
	}
	return key, nil
}

// setTask gives the task of the Arc with key the settings next. stored are the settings
// that it has now. A nil stored means that the Arc has no task: it gets one on the rack
// on. A nil next takes the Arc off its rack, which deletes its task.
func (w Writer) setTask(
	ctx context.Context,
	key Key,
	stored, next *taskSettings,
	on resource.ID,
) error {
	if lo.FromPtr(stored) == lo.FromPtr(next) && (stored == nil) == (next == nil) {
		return nil
	}
	if next == nil {
		_, err := w.UpdateTask(ctx, key, TaskUpdate{Unbind: true})
		return err
	}
	update := TaskUpdate{AutoStart: &next.AutoStart, Performance: &next.Performance}
	if stored == nil {
		if on.IsZero() {
			return validate.PathedError(errors.Wrap(
				validate.ErrValidation, "needs a rack, since the Arc has no task yet",
			), taskField)
		}
		r, err := rack.KeyFromResourceID(on)
		if err != nil {
			return validate.PathedError(err, "rack")
		}
		update.Rack = &r
	}
	_, err := w.UpdateTask(ctx, key, update)
	return err
}

// replace gives the stored Arc with the key of next the name, the directory, and the
// source of next, and the units of fields, its file. All but the units change by edits
// of w that each open editor applies. It returns a validation error when the source of
// next has another mode, and query.ErrNotFound when no Arc has the key.
func (s *Service) replace(
	ctx context.Context,
	w Writer,
	next Base,
	fields treeFields,
) error {
	var a Arc
	if err := gorp.BindValue(w.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Arc](next.Key)), &a).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	acts, edits, err := s.sourceChanges(a, next.Source)
	if err != nil {
		return err
	}
	prev := a.Base()
	if prev.Name != next.Name {
		acts = append(acts, NewSetAction(SetPayload{
			Path: []string{"name"}, Value: next.Name,
		}))
	}
	if lo.FromPtr(prev.Folder) != lo.FromPtr(next.Folder) {
		acts = append(acts, NewSetFolderAction(
			SetFolderPayload{Folder: lo.FromPtr(next.Folder)},
		))
	}
	changed := a
	changed.SetBase(next)
	uses, err := s.unitsOfFile(ctx, w.tx, changed, fields, &a)
	if err != nil {
		return err
	}
	if !slices.Equal(uses, prev.Units) {
		if err := w.storeBase(ctx, next.Key, func(b *Base) {
			b.Units = uses
		}); err != nil {
			return err
		}
		w.resyncs.add(w.tx, next.Key)
	}
	if len(acts) > 0 {
		if err := w.WithDispatchKey("").Apply(ctx, next.Key, acts...); err != nil {
			return err
		}
	}
	if len(edits) == 0 {
		return nil
	}
	return w.EditText(ctx, next.Key, edits)
}

// sourceChanges returns the actions and the text edits that give the stored Arc a the
// source to. It returns a validation error when a has a source of another mode.
func (s *Service) sourceChanges(a Arc, to Source) ([]Action, []arctext.Edit, error) {
	switch to := to.Variant.(type) {
	case TextSource:
		from, ok := a.Base().Source.Variant.(TextSource)
		if !ok {
			return nil, nil, errWrongMode(a.Base(), ModeText)
		}
		return nil, arctext.Diff(from.Text.Materialize().Raw, to.Text.Raw), nil
	case GraphSource:
		// Compares in the form that a file gives the graph, so that a file with no
		// change writes nothing.
		s.prepareExport(&a)
		from, ok := versions.RewriteText(a).Base().Source.Variant.(GraphSource)
		if !ok {
			return nil, nil, errWrongMode(a.Base(), ModeGraph)
		}
		acts, err := graphChanges(from.Graph, to.Graph)
		return acts, nil, err
	}
	return nil, nil, nil
}

// graphChanges returns the actions that turn the graph from into to, with the nodes and
// the edges in the order of to. An action puts a new node or edge last, so the ones
// that no longer stand in that order are removed and added again. It returns a
// validation error when the functions differ, since no action changes them.
func graphChanges(from, to graph.Graph) ([]Action, error) {
	same, err := equalJSON(from.Functions, to.Functions)
	if err != nil {
		return nil, err
	}
	if !same {
		return nil, validate.PathedError(errors.Wrap(
			validate.ErrValidation, "a file cannot change the functions of a graph",
		), "source", "graph", "functions")
	}
	var acts []Action
	nodes := inOrder(from.Nodes, to.Nodes, func(a, b graph.Node) bool {
		return a.Key == b.Key
	})
	kept := make(map[string]graph.Node, nodes)
	for _, n := range to.Nodes[:nodes] {
		kept[n.Key] = n
	}
	for _, n := range from.Nodes {
		if _, ok := kept[n.Key]; !ok {
			acts = append(acts, NewRemoveNodeAction(RemoveNodePayload{Key: n.Key}))
		}
	}
	edges := lo.Filter(from.Edges, func(e graph.Edge, _ int) bool {
		_, source := kept[e.Source.Node]
		_, target := kept[e.Target.Node]
		return source && target
	})
	stay := inOrder(edges, to.Edges, func(a, b graph.Edge) bool { return a == b })
	for _, e := range edges {
		if !slices.Contains(to.Edges[:stay], e) {
			acts = append(acts, NewRemoveEdgeAction(RemoveEdgePayload{Key: e.Key}))
		}
	}
	for i, n := range to.Nodes {
		if i >= nodes || !slices.Contains(from.Nodes, n) {
			acts = append(acts, NewSetNodeAction(SetNodePayload{Node: n}))
		}
	}
	changed, err := inputChanges(from, to, kept)
	if err != nil {
		return nil, err
	}
	acts = append(acts, changed...)
	for _, e := range to.Edges[stay:] {
		acts = append(acts, NewAddEdgeAction(AddEdgePayload{Edge: e}))
	}
	return acts, nil
}

// inputChanges returns the actions that turn the node inputs of from into those of to.
// kept are the nodes that keep their inputs, and every other node of from lost them.
func inputChanges(
	from, to graph.Graph,
	kept map[string]graph.Node,
) ([]Action, error) {
	left := make(map[string]msgpack.EncodedJSON, len(from.Inputs))
	for key, inputs := range from.Inputs {
		_, stays := kept[key]
		if stays || !slices.ContainsFunc(from.Nodes, func(n graph.Node) bool {
			return n.Key == key
		}) {
			left[key] = inputs
		}
	}
	var acts []Action
	for _, key := range slices.Sorted(maps.Keys(left)) {
		if _, ok := to.Inputs[key]; !ok {
			acts = append(acts, NewRemoveAction(RemovePayload{
				Path: []string{"graph", "inputs"}, Key: key,
			}))
		}
	}
	for _, key := range slices.Sorted(maps.Keys(to.Inputs)) {
		if stored, ok := left[key]; ok {
			same, err := equalJSON(stored, to.Inputs[key])
			if err != nil {
				return nil, err
			}
			if same {
				continue
			}
		}
		acts = append(acts, NewSetAction(SetPayload{
			Path: []string{"graph", "inputs", key}, Value: to.Inputs[key],
		}))
	}
	return acts, nil
}

// inOrder returns how many of the first items of to are in from in the same order.
func inOrder[T any](from, to []T, same func(a, b T) bool) int {
	var n int
	for _, item := range from {
		if n < len(to) && same(item, to[n]) {
			n++
		}
	}
	return n
}

// equalJSON reports whether a and b have the same JSON form.
func equalJSON(a, b any) (bool, error) {
	first, err := json.Marshal(a, json.Deterministic(true))
	if err != nil {
		return false, err
	}
	second, err := json.Marshal(b, json.Deterministic(true))
	return string(first) == string(second), err
}
