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
	"fmt"
	"slices"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc/versions"
	v5 "github.com/synnaxlabs/synnax/pkg/service/arc/versions/v5"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	channelversions "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v3"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex/report"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/jsonschema"
	"github.com/synnaxlabs/x/set"
)

var _ imex.ImportExporter = (*Service)(nil)

// Type implements imex.ImportExporter.
func (s *Service) Type() resource.Type { return resource.TypeArc }

// Match reports whether body is a legacy Console Arc state, which persists the graph
// inline alongside text and mode. The markers are frozen historical file shapes.
func (*Service) Match(body map[string]any) bool {
	_, hasGraph := body["graph"]
	_, hasMode := body["mode"]
	_, hasText := body["text"]
	return hasGraph && (hasMode || hasText)
}

// RequiresLinks reports false: an Arc compiles with no channel in a node input, and the
// import keeps an input that holds 0 as no channel.
func (*Service) RequiresLinks() bool { return false }

// Format implements imex.Importer.
func (*Service) Format(typ string) imex.Format {
	f := imex.Format{
		Type:       resource.TypeArc,
		Version:    versions.Latest,
		Definition: versions.DefinitionOf(typ),
		Absent: []string{
			"folder", "reads", "writes", channelversions.UnitsField,
		},
		Added: map[string]*jsonschema.Schema{
			channelversions.UnitsField: channelversions.FileUnitsSchema(),
		},
		Links: versions.Links,
		Text:  textFile,
	}
	if typ != versions.FileType(TypeModule) {
		f.Added[taskField] = taskSchema()
	}
	return f
}

// Export retrieves the Arc identified by id from snap and serializes it, stamping
// versions.Latest. Each channel input of a graph node that holds a channel key holds it
// as a channel.Key, so the channel link options of an export write its path. The file
// names the unit that the Arc reads each of its channels in, and the file of an Arc
// with a task holds the settings of the task. Export returns query.ErrNotFound if no
// Arc has id.Key.
func (s *Service) Export(
	ctx context.Context,
	snap gorp.Snapshot,
	id resource.ID,
) (imex.Envelope, error) {
	key, err := uuid.Parse(id.Key)
	if err != nil {
		return imex.Envelope{}, err
	}
	var a Arc
	if err = s.NewRetrieve().
		Where(MatchKeys(key)).
		Entry(&a).
		Exec(ctx, snap); err != nil {
		return imex.Envelope{}, err
	}
	s.prepareExport(&a)
	units, err := s.exportUnits(ctx, snap, a.Base())
	if err != nil {
		return imex.Envelope{}, err
	}
	settings, err := s.settingsOf(ctx, snap, key)
	if err != nil {
		return imex.Envelope{}, err
	}
	return s.envelopeOf(a, units, settings)
}

// Lift implements imex.Importer. The text of a file at versions.Latest stays as it is.
func (s *Service) Lift(
	ctx context.Context,
	env imex.Envelope,
) (imex.Envelope, error) {
	a, fields, err := s.decodeFile(ctx, env)
	if err != nil {
		return imex.Envelope{}, err
	}
	b := a.Base()
	if env.Version == versions.Latest {
		fields.setText(&b)
	}
	if src, ok := b.Source.Variant.(TextSource); ok {
		b.Source.Variant = withDocument(src)
	}
	a.SetBase(b)
	s.prepareExport(&a)
	return s.envelopeOf(a, fields.units, fields.Task)
}

// envelopeOf serializes a, which prepareExport changed, and the units of its channels.
// Its task has settings, or nil for an Arc with no task.
func (s *Service) envelopeOf(
	a Arc,
	units []channelversions.FileUnit,
	settings *taskSettings,
) (imex.Envelope, error) {
	env := imex.Envelope{
		Version: versions.Latest, Type: string(s.Type()), Name: a.Base().Name,
	}
	if err := env.Encode(v5.File{Arc: a, Units: units}); err != nil {
		return imex.Envelope{}, err
	}
	if settings != nil {
		env.Add(taskField, settings)
	}
	return env, nil
}

// RetiredIndexes are the index channels of v0.62 that the upgrade removed and that an
// Arc of a v0.62 file can still use.
type RetiredIndexes struct {
	// Names holds each one that no channel stands for any more, with its old name and
	// key.
	Names []channel.Channel
	// Convert moves the Arc off the index channels, once its texts name each other
	// channel by its path. Nil when there is nothing to move.
	Convert func(ctx context.Context, a *Arc) error
}

// Decode decodes env into an Arc that its Write persists. The key and the handle on the
// wire are discarded so every import mints a new resource. Each channel input of a
// graph node decodes with the envelope's decode options, so a path in the file reads as
// the key of its channel. An unknown envelope version is a path-scoped validation
// error.
//
// The Write puts the Arc of a file of a tree in the project and the directory of opts,
// or changes the Arc opts.Record, and gives the Arc the task of the file. A file older
// than versions.PathVersion says nothing about a task, so opts.Record keeps its own.
// From any other file, it makes a new global Arc in the root folder, with no task.
//
// An Arc reads a channel that the file names no unit for in the unit that the channel
// has now. The Arc of a file older than versions.PathVersion ignores that unit, since
// its numbers are from before it. The Arc opts.Record keeps the unit that it has.
func (s *Service) Decode(ctx context.Context, env imex.Envelope) (imex.Write, error) {
	a, fields, err := s.decodeFile(ctx, env)
	if err != nil {
		return nil, err
	}
	b := a.Base()
	b.Handle, b.Project = "", nil
	a.SetBase(b)
	return func(
		ctx context.Context,
		tx gorp.Tx,
		opts imex.ImportOptions,
	) (resource.ID, error) {
		if opts.Tree && !fields.old {
			return s.writeTree(ctx, tx, a, fields, opts)
		}
		var reads, writes []channel.Key
		if fields.old {
			var err error
			if reads, writes, err = s.convertOld(ctx, tx, &a, opts); err != nil {
				return resource.ID{}, err
			}
		}
		// A file can hold the channel keys of another Core.
		if _, err := s.table.DropDangling(ctx, tx, &a); err != nil {
			return resource.ID{}, err
		}
		key, err := s.writeAlone(ctx, tx, a, fields, opts)
		if err != nil {
			return resource.ID{}, err
		}
		if len(reads) > 0 || len(writes) > 0 {
			if err := s.NewWriter(tx).storeKeys(ctx, key, reads, writes); err != nil {
				return resource.ID{}, err
			}
		}
		return ResourceID(key), nil
	}, nil
}

// writeAlone writes a, the Arc of a file with fields that is not a file of a tree at a
// version of trees, and returns its key.
func (s *Service) writeAlone(
	ctx context.Context,
	tx gorp.Tx,
	a Arc,
	fields treeFields,
	opts imex.ImportOptions,
) (Key, error) {
	if opts.Tree {
		id, err := s.writeOldTree(ctx, tx, a, fields, opts)
		if err != nil {
			return Key{}, err
		}
		return resource.ParseUUIDKey(id)
	}
	b := a.Base()
	var err error
	if b.Units, err = s.unitsOfFile(ctx, tx, a, fields, nil); err != nil {
		return Key{}, err
	}
	a.SetBase(b)
	if err = s.NewWriter(tx).Create(ctx, &a); err != nil {
		return Key{}, err
	}
	return a.Base().Key, nil
}

// convertOld changes a, the Arc of a file older than versions.PathVersion, so that its
// texts name each channel by its path, use no index channel that the upgrade removed,
// and call no function that only the compiler can call now. It returns the lists that
// writePaths returns.
func (s *Service) convertOld(
	ctx context.Context,
	tx gorp.Tx,
	a *Arc,
	opts imex.ImportOptions,
) (reads, writes []channel.Key, err error) {
	var retired RetiredIndexes
	if s.cfg.ImportRetired != nil && opts.Move != nil {
		if retired, err = s.cfg.ImportRetired(ctx, tx, *a, opts); err != nil {
			return nil, nil, err
		}
	}
	if reads, writes, err = s.writePaths(
		ctx, tx, a, retired.Names, opts,
	); err != nil {
		return nil, nil, err
	}
	if retired.Convert != nil {
		if err = retired.Convert(ctx, a); err != nil {
			return nil, nil, err
		}
	}
	return reads, writes, s.convertFileCalls(ctx, tx, a, opts)
}

// convertFileCalls is ConvertCalls for a, the Arc of a file older than
// versions.PathVersion. It reads the channels and the modules as the Arc that the
// import writes does, and writes a warning status when that Arc does something else.
func (s *Service) convertFileCalls(
	ctx context.Context,
	tx gorp.Tx,
	a *Arc,
	opts imex.ImportOptions,
) error {
	read, reader, err := s.fileReader(ctx, tx, *a, opts)
	if err != nil {
		return err
	}
	calls, err := s.convertCalls(
		ctx, tx, &read, func(channels unitChannels) moduleReader {
			return s.moduleSource(tx, reader, channels)
		},
	)
	if err != nil {
		return err
	}
	b := a.Base()
	b.Source = read.Base().Source
	a.SetBase(b)
	message, description := calls.Warning()
	if message == "" {
		return nil
	}
	return s.report(ctx, tx, opts, status.Status[any]{
		Name:        b.Name,
		Variant:     status.VariantWarning,
		Message:     message,
		Description: description,
	})
}

// fileReader returns a, the Arc of a file older than versions.PathVersion, with the
// project and the units that the import with opts gives it, and that project.
func (s *Service) fileReader(
	ctx context.Context,
	tx gorp.Tx,
	a Arc,
	opts imex.ImportOptions,
) (Arc, *project.Key, error) {
	b := a.Base()
	var err error
	if b.Project, err = project.SharedOwner(opts.Parent, opts.Tree); err != nil {
		return Arc{}, nil, err
	}
	a.SetBase(b)
	var prev *Arc
	if opts.Record != nil {
		key, err := resource.ParseUUIDKey(*opts.Record)
		if err != nil {
			return Arc{}, nil, err
		}
		prev = new(Arc)
		if err = s.NewRetrieve().
			Where(MatchKeys(key)).
			Entry(prev).
			Exec(ctx, tx); err != nil {
			return Arc{}, nil, err
		}
	}
	if b.Units, err = s.unitsOfFile(
		ctx, tx, a, treeFields{old: true}, prev,
	); err != nil {
		return Arc{}, nil, err
	}
	a.SetBase(b)
	return a, b.Project, nil
}

// decodeFile returns the Arc of env, and the fields that a file of a tree adds to it.
func (s *Service) decodeFile(
	ctx context.Context,
	env imex.Envelope,
) (a Arc, fields treeFields, err error) {
	if a, err = versions.DecodeImExEnvelope(ctx, env); err != nil {
		return Arc{}, treeFields{}, err
	}
	if err = s.readChannelInputs(&a, env.DecodeOptions()); err != nil {
		return Arc{}, treeFields{}, err
	}
	if env.Version < versions.PathVersion {
		return a, treeFields{old: true}, nil
	}
	if fields, err = env.Decode[treeFields](); err != nil {
		return Arc{}, treeFields{}, err
	}
	if err = fields.validate(a.Type()); err != nil {
		return Arc{}, treeFields{}, err
	}
	fields.units, err = versions.DecodeUnits(env)
	return a, fields, err
}

// writePaths writes, in each text of a, the path of each global channel of tx in a
// folder that a bare name reads, when only that channel holds the name
// (channel.ImportRename). It returns the lists of a: the channels in folders that the
// texts still read and write by a bare name (channelv1.Rewriter.Held). For each name
// that several channels hold and that a text reads or writes, it writes a warning
// status. Of a text that does not analyze, each bare name counts. Each channel of
// retired holds its name too, and a name that only it holds stays.
func (s *Service) writePaths(
	ctx context.Context,
	tx gorp.Tx,
	a *Arc,
	retired []channel.Channel,
	opts imex.ImportOptions,
) (reads, writes []channel.Key, err error) {
	var live []channel.Channel
	if err = s.cfg.Channel.NewRetrieve().Entries(&live).Exec(ctx, tx); err != nil {
		return nil, nil, err
	}
	live = lo.Filter(live, func(c channel.Channel, _ int) bool {
		return c.Project == nil
	})
	channels := slices.Concat(live, retired)
	if err = s.upgradeText(ctx, tx, a, channels, opts); err != nil {
		return nil, nil, err
	}
	renames, err := channel.ImportRename(ctx, tx, channels)
	if err != nil {
		return nil, nil, err
	}
	w := channelv1.Rewriter{Renames: renames, Ambient: NewStoredSymbols()}
	used := make(set.Set[channel.Key])
	done := func(src channelv1.Source, res channelv1.Result) error {
		r, wr, err := w.Held(ctx, src, res)
		if err != nil {
			return err
		}
		reads = append(reads, r...)
		writes = append(writes, wr...)
		allReads, allWrites, analyzed, err := w.Channels(ctx, src)
		if err != nil {
			return err
		}
		used.Add(allReads...)
		used.Add(allWrites...)
		if !analyzed {
			used.Add(w.Named(src)...)
		}
		return nil
	}
	b := a.Base()
	if _, err = RewriteSource(ctx, w, a.Type(), &b.Source, done); err != nil {
		return nil, nil, err
	}
	a.SetBase(b)
	if err = s.reportRepeats(
		ctx, tx, b.Name, used, channels, retired, opts,
	); err != nil {
		return nil, nil, err
	}
	slices.Sort(reads)
	slices.Sort(writes)
	return slices.Compact(reads), slices.Compact(writes), nil
}

// upgradeText rewrites, in the texts of a, each name struct (NameStructs), then each
// name with a '-' (channelv1.Dashes), which channels resolve, and then each cast that
// Arc now reads in another way (channelv1.Casts). It writes a warning status for each
// cast that Casts warns about, and for each name that it kept or that has a second
// reading.
func (s *Service) upgradeText(
	ctx context.Context,
	tx gorp.Tx,
	a *Arc,
	channels []channel.Channel,
	opts imex.ImportOptions,
) error {
	texts := make(map[channel.Key]channelv1.TextChannel, len(channels))
	for _, c := range channels {
		texts[c.Key()] = channelv1.TextChannel{Name: c.Name, DataType: c.DataType}
	}
	renames, err := channelv1.DashRename(tx, texts)
	if err != nil {
		return err
	}
	name, ambient := a.Base().Name, NewStoredSymbols()
	report := func(src channelv1.Source, res channelv1.Result) error {
		for _, site := range res.TextSites(a.ResourceID(), src.Function) {
			message, description := site.Report(name)
			st := status.Status[any]{
				Name:        name,
				Variant:     status.VariantWarning,
				Message:     message,
				Description: description,
			}
			if err := s.report(ctx, tx, opts, st); err != nil {
				return err
			}
		}
		return nil
	}
	structName, err := channelv1.StructName(tx)
	if err != nil {
		return err
	}
	structs := channelv1.NewFileStructs(
		renames, ambient, Texts(a.Type(), a.Base().Source), structName,
	)
	if _, err = NameStructs(ctx, structs, a, report); err != nil {
		return err
	}
	reader, err := project.SharedOwner(opts.Parent, opts.Tree)
	if err != nil {
		return err
	}
	b := a.Base()
	dashes, err := channelv1.NewDashes(ctx, renames, ambient, Texts(a.Type(), b.Source))
	if err != nil {
		return err
	}
	for _, w := range []channelv1.TextRewriter{
		dashes,
		channelv1.Casts{
			Renames: renames,
			Ambient: ambient,
			Modules: func() symbol.ModuleResolver { return s.importLoader(tx, reader) },
		},
	} {
		if _, err = RewriteSource(ctx, w, a.Type(), &b.Source, report); err != nil {
			return err
		}
	}
	a.SetBase(b)
	return nil
}

// reportRepeats writes a warning status for each channel of used whose name more than
// one of channels holds, for the text of the Arc named name. It gives the count of the
// channels of that name and names none of them. No text can read one of retired, which
// are among channels.
func (s *Service) reportRepeats(
	ctx context.Context,
	tx gorp.Tx,
	name string,
	used set.Set[channel.Key],
	channels, retired []channel.Channel,
	opts imex.ImportOptions,
) error {
	gone := set.New(lo.Map(retired, func(c channel.Channel, _ int) channel.Key {
		return c.Key()
	})...)
	holders := make(map[string][]channel.Channel)
	for _, c := range channels {
		holders[c.Name] = append(holders[c.Name], c)
	}
	for _, c := range channels {
		repeated := holders[c.Name]
		if !used.Contains(c.Key()) || len(repeated) < 2 {
			continue
		}
		live := lo.Reject(repeated, func(h channel.Channel, _ int) bool {
			return gone.Contains(h.Key())
		})
		reads := "It reads the top-level channel, as a bare name now does. To read " +
			"another, use its path."
		if lo.NoneBy(live, func(h channel.Channel) bool { return h.Group == nil }) {
			reads = "No top-level channel holds the name, so the Arc does not " +
				"compile until its text reads one of them by its path."
		}
		if len(live) == 0 {
			reads = "Each of them was a time channel that is gone, so the Arc does not " +
				"compile until its text reads the time of a data channel, such as " +
				"`time.of(ai_0)`."
		} else if len(live) < len(repeated) {
			reads += " One of them was a time channel that is gone. If the text means " +
				"it, write `time.of` and a data channel, such as `time.of(ai_0)`."
		}
		st := status.Status[any]{
			Name:    name,
			Variant: status.VariantWarning,
			Message: "Kept a channel name that several channels hold",
			Description: fmt.Sprintf(
				"The text of Arc %q reads %q, which %d channels hold. A file from an "+
					"older Core cannot tell which one it means, so the import kept the "+
					"name. %s",
				name,
				c.Name,
				len(repeated),
				reads,
			),
		}
		if err := s.report(ctx, tx, opts, st); err != nil {
			return err
		}
	}
	return nil
}

// report stores or logs st as report.Write does.
func (s *Service) report(
	ctx context.Context,
	tx gorp.Tx,
	opts imex.ImportOptions,
	st status.Status[any],
) error {
	return report.Write(ctx, tx, opts, s.cfg.Status, s.cfg.Instrumentation, st)
}
