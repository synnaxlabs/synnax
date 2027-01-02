// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/arc/folder"
	"github.com/synnaxlabs/synnax/pkg/service/arc/program"
	"github.com/synnaxlabs/synnax/pkg/service/arc/ranges"
	arcstatus "github.com/synnaxlabs/synnax/pkg/service/arc/status"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	groupv1 "github.com/synnaxlabs/synnax/pkg/service/group/versions/v1"
	ontology "github.com/synnaxlabs/synnax/pkg/service/ontology/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
)

// ontologyDropMigration deletes every stored ontology resource and relationship, and
// logs each label edge it deletes. It must run after every migration that reads the
// ontology.
var ontologyDropMigration = migrate.New(
	"v61_drop_ontology",
	func(ctx context.Context, tx gorp.Tx, ins alamos.Instrumentation) error {
		labels, err := ontology.RetrieveRelationships(
			ctx,
			tx,
			func(rel ontology.Relationship) bool {
				return rel.Type == ontology.RelationshipTypeLabeledBy
			},
		)
		if err != nil {
			return err
		}
		for _, rel := range labels {
			ins.L.Warn(
				"dropped a label from a resource that cannot hold labels",
				zap.Stringer("label", rel.To),
				zap.Stringer("resource", rel.From),
			)
		}
		return ontology.Drop(ctx, tx)
	},
)

// newGroupRemovalReport returns a migration that writes a warning status for each
// member that the group migrations removed from a group. It must run before
// ontologyDropMigration.
func newGroupRemovalReport(
	res *resource.Service,
	statuses *status.Service,
) gorp.Migration {
	return migrate.New(
		"v61_report_group_removals",
		func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
			removals, err := groupv1.RetrieveRemovals(ctx, tx)
			if err != nil || len(removals) == 0 {
				return err
			}
			var ids []resource.ID
			for _, r := range removals {
				if res.Provides(r.Member.Type) {
					ids = append(ids, r.Member)
				}
			}
			found, err := res.Retrieve(ctx, tx, everyRecord, ids...)
			if err != nil {
				return err
			}
			names := make(map[resource.ID]string, len(found))
			for _, r := range found {
				names[r.ID] = r.Name
			}
			w := statuses.NewWriter(tx)
			for _, r := range removals {
				name, ok := names[r.Member]
				if !ok {
					name = r.Member.Key
				}
				noun := resource.Noun(r.Member.Type)
				s := status.Status[any]{
					Name:        r.GroupName,
					Variant:     status.VariantWarning,
					Message:     fmt.Sprintf("Removed %s from group", noun),
					Description: r.Describe(noun, name),
					Time:        telem.Now(),
				}
				if err := w.Set(ctx, &s); err != nil {
					return err
				}
			}
			return nil
		},
	)
}

// structArcMigration gives each name struct of an Arc a new name, or puts it in quotes
// when it reads a channel (channelv1.Structs). A module named struct takes the new name
// too, and so does each folder of that name that holds a module, since import paths
// name them. It runs before every other pass that reads the text of an Arc.
var structArcMigration = migrate.New(
	"v63_struct_names",
	func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
		channels, err := storedChannels(ctx, tx)
		if err != nil {
			return err
		}
		renames, err := channelv1.DashRename(tx, channels)
		if err != nil {
			return err
		}
		arcs, err := storedArcs(ctx, tx)
		if err != nil {
			return err
		}
		var folders []folder.Folder
		if err = gorp.BindValues(
			gorp.NewRetrieve[folder.Key, *folder.Folder](), &folders,
		).Exec(ctx, tx); err != nil {
			return err
		}
		taken := lo.Map(folders, func(f folder.Folder, _ int) string {
			return f.Name
		})
		for _, a := range arcs {
			taken = append(taken, a.Base().Name)
		}
		srcs := lo.FlatMap(arcs, func(a arc.Arc, _ int) []channelv1.Source {
			return arc.Texts(a.Type(), a.Base().Source)
		})
		w := channelv1.NewStructs(renames, storedArcSymbols(), srcs, taken...)
		if err = updateArcs(ctx, tx, arcs, func(
			a *arc.Arc,
			stage func(channelv1.Source, channelv1.Result) error,
		) (bool, error) {
			return arc.NameStructs(ctx, w, a, stage)
		}); err != nil {
			return err
		}
		renamed := structFolders(folders, arcs)
		for i := range renamed {
			renamed[i].Name = w.ModuleName()
		}
		if err = channelv1.SetStructName(ctx, tx, w.ModuleName()); err != nil {
			return err
		}
		return gorp.WrapWriter[folder.Key, *folder.Folder](tx).
			Set(ctx, lo.ToSlicePtr(renamed)...)
	},
)

// structFolders returns each of folders named struct that holds a module of arcs, or a
// folder that does.
func structFolders(
	folders []folder.Folder,
	arcs []arc.Arc,
) []folder.Folder {
	byKey := lo.KeyBy(folders, func(f folder.Folder) folder.Key {
		return f.Key
	})
	found := make(map[folder.Key]folder.Folder)
	for _, a := range arcs {
		if a.Type() != arc.TypeModule {
			continue
		}
		for at := a.Base().Folder; at != nil; at = byKey[*at].Parent {
			if f := byKey[*at]; f.Name == channelv1.StructWord {
				found[*at] = f
			}
		}
	}
	return lo.Values(found)
}

// dashedArcMigration rewrites each name with a '-' in the text of each Arc and in the
// function bodies of each graph (channelv1.Dashes). It runs before every pass that
// reads those texts, which read a '-' as a minus.
var dashedArcMigration = migrate.New(
	"v63_dashed_arc_names",
	func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
		channels, err := storedChannels(ctx, tx)
		if err != nil {
			return err
		}
		renames, err := channelv1.DashRename(tx, channels)
		if err != nil {
			return err
		}
		arcs, err := storedArcs(ctx, tx)
		if err != nil {
			return err
		}
		srcs := lo.FlatMap(arcs, func(a arc.Arc, _ int) []channelv1.Source {
			return arc.Texts(a.Type(), a.Base().Source)
		})
		w, err := channelv1.NewDashes(ctx, renames, storedArcSymbols(), srcs)
		if err != nil {
			return err
		}
		return rewriteArcs(ctx, tx, w, arcs)
	},
)

// newCastMigration returns the migration that rewrites each cast in an Arc that Arc now
// reads in another way, so that it keeps its v0.62 value (channelv1.Casts). It runs
// after dashedArcMigration, so each '-' is an operator, and before every pass that
// needs the text of an Arc to compile.
func newCastMigration(service *arc.Service) gorp.Migration {
	return newStoredMigration(
		"v63_casts",
		service,
		func(
			renames *channelv1.Renames,
			ambient []*symbol.Symbol,
			source channelv1.ModuleSource,
		) channelv1.TextRewriter {
			return channelv1.NewStoredCasts(renames, ambient, source)
		},
	)
}

// newNegationMigration returns the migration that writes each '-' on a value of an
// unsigned type in an Arc as a subtraction from 0 (channelv1.Negations). It runs after
// newCastMigration, and before every pass that needs the text of an Arc to compile.
func newNegationMigration(service *arc.Service) gorp.Migration {
	return newStoredMigration(
		"v63_unsigned_negations",
		service,
		func(
			renames *channelv1.Renames,
			ambient []*symbol.Symbol,
			source channelv1.ModuleSource,
		) channelv1.TextRewriter {
			return channelv1.NewStoredNegations(renames, ambient, source)
		},
	)
}

// newStoredMigration returns the migration name, which rewrites each Arc with the
// rewriter of newRewriter. That rewriter reads the modules that service stores.
func newStoredMigration(
	name string,
	service *arc.Service,
	newRewriter func(
		*channelv1.Renames,
		[]*symbol.Symbol,
		channelv1.ModuleSource,
	) channelv1.TextRewriter,
) gorp.Migration {
	return migrate.New(
		name,
		func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
			channels, err := storedChannels(ctx, tx)
			if err != nil {
				return err
			}
			renames, err := channelv1.DashRename(tx, channels)
			if err != nil {
				return err
			}
			arcs, err := storedArcs(ctx, tx)
			if err != nil {
				return err
			}
			w := newRewriter(renames, storedArcSymbols(), service.StoredModules(tx))
			return rewriteArcs(ctx, tx, w, arcs)
		},
	)
}

// arcTextMigration writes the new name of each renamed channel into the text of each
// Arc and into the function bodies of each graph (channelv1.TextRename). It runs before
// newRenameReport deletes the staged renames, and before anything compiles an Arc.
var arcTextMigration = migrate.New(
	"v63_rename_arc_channels",
	func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
		channels, err := storedChannels(ctx, tx)
		if err != nil {
			return err
		}
		renames, err := channelv1.TextRename(tx, channels)
		if err != nil || renames == nil {
			return err
		}
		arcs, err := storedArcs(ctx, tx)
		if err != nil {
			return err
		}
		w := channelv1.Rewriter{Renames: renames, Ambient: storedArcSymbols()}
		return rewriteArcs(ctx, tx, w, arcs)
	},
)

// channelKeyMigration writes the path of a channel in place of its key in the text of
// each automation (channelv1.ChannelKeys). It runs after newPathMigration, since a path
// is the last name that the upgrade gives a channel, and before the migrations that
// look for the names of index channels in the texts.
var channelKeyMigration = migrate.New(
	"v63_arc_channel_keys",
	func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
		arcs, err := storedArcs(ctx, tx)
		if err != nil || len(arcs) == 0 {
			return err
		}
		var channels []channel.Channel
		if err = gorp.BindValues(gorp.NewRetrieve[channel.Key, *channel.Channel](), &channels).
			Exec(ctx, tx); err != nil {
			return err
		}
		paths, err := channel.Paths(ctx, tx, channels)
		if err != nil {
			return err
		}
		w := channelv1.ChannelKeys{
			Paths:   make(map[channel.Key]string, len(channels)),
			Ambient: storedArcSymbols(),
		}
		for i, path := range channel.PathTexts(paths) {
			w.Paths[channels[i].Key()] = path
		}
		return rewriteArcs(ctx, tx, w, arcs)
	},
)

// storedChannels returns each channel of tx as the text passes read it, by key.
func storedChannels(
	ctx context.Context,
	tx gorp.Tx,
) (map[channel.Key]channelv1.TextChannel, error) {
	var channels []channel.Channel
	if err := gorp.BindValues(gorp.NewRetrieve[channel.Key, *channel.Channel](), &channels).
		Exec(ctx, tx); err != nil {
		return nil, err
	}
	texts := make(map[channel.Key]channelv1.TextChannel, len(channels))
	for _, c := range channels {
		texts[c.Key()] = channelv1.TextChannel{Name: c.Name, DataType: c.DataType}
	}
	return texts, nil
}

func storedArcs(ctx context.Context, tx gorp.Tx) ([]arc.Arc, error) {
	var arcs []arc.Arc
	err := gorp.BindValues(gorp.NewRetrieve[arc.Key, *arc.Arc](), &arcs).Exec(ctx, tx)
	return arcs, err
}

// rewriteArcs rewrites the text of each of arcs with w, stores each one that changed,
// and stages what w kept or warns about.
func rewriteArcs(
	ctx context.Context,
	tx gorp.Tx,
	w channelv1.TextRewriter,
	arcs []arc.Arc,
) error {
	return updateArcs(ctx, tx, arcs, func(
		a *arc.Arc,
		stage func(channelv1.Source, channelv1.Result) error,
	) (bool, error) {
		b := a.Base()
		rewritten, err := arc.RewriteSource(ctx, w, a.Type(), &b.Source, stage)
		if err != nil || !rewritten {
			return false, err
		}
		a.SetBase(b)
		return true, nil
	})
}

// updateArcs runs update on each of arcs and stores each one that it reports as
// changed. update gets a function that stages what the rewrite of one text kept or
// warns about.
func updateArcs(
	ctx context.Context,
	tx gorp.Tx,
	arcs []arc.Arc,
	update func(
		*arc.Arc,
		func(channelv1.Source, channelv1.Result) error,
	) (bool, error),
) error {
	var changed []arc.Arc
	for _, a := range arcs {
		updated, err := update(&a, func(
			src channelv1.Source,
			res channelv1.Result,
		) error {
			return channelv1.StageKept(ctx, tx, a.ResourceID(), src.Function, res)
		})
		if err != nil {
			return err
		}
		if updated {
			changed = append(changed, a)
		}
	}
	return gorp.WrapWriter[arc.Key, *arc.Arc](tx).Set(ctx, lo.ToSlicePtr(changed)...)
}

// storedArcSymbols returns the symbols that a stored Arc reads with no import.
func storedArcSymbols() []*symbol.Symbol {
	return slices.Concat(
		stl.NewSymbols(),
		arcstatus.NewSymbols(),
		program.NewSymbols(),
		ranges.NewSymbols(),
	)
}

// moduleClashMigration renames each top-level channel folder through which a stored Arc
// reads a module member: the folder is named like the module and holds a channel named
// like the member, so the path would also name the member. The folder takes the first
// free suffix among the top-level channels and folders, and the rename is staged
// (StageRename). It runs before the Arc text pass.
var moduleClashMigration = migrate.New(
	"v63_module_clashes",
	func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
		reads, err := moduleReads(ctx, tx)
		if err != nil || len(reads) == 0 {
			return err
		}
		top, err := readTopLevel(ctx, tx)
		if err != nil {
			return err
		}
		var renamed []group.Group
		for _, f := range top.folders {
			held := top.held[f.Key]
			if !slices.ContainsFunc(reads[f.Name].Slice(), held.Contains) {
				continue
			}
			name := channelv1.FreeName(f.Name, top.names.Contains)
			top.names.Add(name)
			if err := channelv1.StageRename(
				ctx,
				tx,
				f.ResourceID(),
				f.Name,
				channelv1.ReasonModule,
			); err != nil {
				return err
			}
			f.Name = name
			renamed = append(renamed, f)
		}
		return gorp.WrapWriter[group.Key, *group.Group](
			tx,
		).Set(ctx, lo.ToSlicePtr(renamed)...)
	},
)

// topLevel holds the top-level channel folders in key order, the names that the
// top-level channels and folders hold, and the names of the channels in each folder.
type topLevel struct {
	folders []group.Group
	names   set.Set[string]
	held    map[group.Key]set.Set[string]
}

func readTopLevel(ctx context.Context, tx gorp.Tx) (topLevel, error) {
	var channels []channel.Channel
	if err := gorp.BindValues(gorp.NewRetrieve[channel.Key, *channel.Channel](), &channels).
		Exec(ctx, tx); err != nil {
		return topLevel{}, err
	}
	var top topLevel
	if err := gorp.BindValues(gorp.NewRetrieve[group.Key, *group.Group]().
		Where(gorp.Match(func(_ gorp.Context, g *group.Group) (bool, error) {
			return g.Scope == resource.TypeChannel && g.Parent == nil, nil
		})), &top.folders).
		Exec(ctx, tx); err != nil {
		return topLevel{}, err
	}
	slices.SortFunc(
		top.folders,
		func(a, b group.Group) int { return a.Key.Compare(b.Key) },
	)
	top.names = make(set.Set[string], len(top.folders))
	top.held = make(map[group.Key]set.Set[string], len(top.folders))
	for _, ch := range channels {
		if ch.Group == nil {
			top.names.Add(ch.Name)
		} else if names, ok := top.held[*ch.Group]; ok {
			names.Add(ch.Name)
		} else {
			top.held[*ch.Group] = set.New(ch.Name)
		}
	}
	for _, f := range top.folders {
		top.names.Add(f.Name)
	}
	return top, nil
}

// moduleReads returns the members that the stored Arcs read from each module, by the
// name of the module.
func moduleReads(
	ctx context.Context,
	tx gorp.Tx,
) (map[string]set.Set[string], error) {
	arcs, err := storedArcs(ctx, tx)
	if err != nil {
		return nil, err
	}
	ambient := storedArcSymbols()
	reads := make(map[string]set.Set[string])
	for _, a := range arcs {
		for _, src := range arc.Texts(a.Type(), a.Base().Source) {
			names, err := channelv1.ModuleReads(src, ambient)
			if err != nil {
				return nil, err
			}
			for _, n := range names {
				if members, ok := reads[n.Head]; ok {
					members.Add(n.Tail)
				} else {
					reads[n.Head] = set.New(n.Tail)
				}
			}
		}
	}
	return reads, nil
}

// newRenameReport returns a migration that writes a warning status for each rename that
// the name and clash passes staged and for each channel name that the text passes left
// as it was, and then deletes the staged renames. newPathMigration reads and deletes
// the staged text sites.
func newRenameReport(res *resource.Service, statuses *status.Service) gorp.Migration {
	return migrate.New(
		"v63_report_renames",
		func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
			renames, err := channelv1.StagedRenames(tx)
			if err != nil {
				return err
			}
			w := statuses.NewWriter(tx)
			if err := reportRenames(ctx, tx, res, w, renames); err != nil {
				return err
			}
			if err := reportTextSites(ctx, tx, res, w); err != nil {
				return err
			}
			return channelv1.ClearRenames(ctx, tx)
		},
	)
}

// reportRenames writes a warning status for each of renames.
func reportRenames(
	ctx context.Context,
	tx gorp.Tx,
	res *resource.Service,
	w status.Writer,
	renames []channelv1.StagedRename,
) error {
	if len(renames) == 0 {
		return nil
	}
	names, err := renamedNames(ctx, tx, res, renames)
	if err != nil {
		return err
	}
	for _, r := range renames {
		s, err := renameStatus(r, names[r.ID])
		if err != nil {
			return err
		}
		if err := w.Set(ctx, &s); err != nil {
			return err
		}
	}
	return nil
}

// reportTextSites writes a warning status for each reference in stored text that the
// text passes left on the old name of a renamed channel or without the quotes that its
// name needs, for each name with a '-' that has a second reading, and for each cast
// that channelv1.Casts warns about (channelv1.StagedTextSites).
func reportTextSites(
	ctx context.Context,
	tx gorp.Tx,
	res *resource.Service,
	w status.Writer,
) error {
	sites, err := channelv1.StagedTextSites(tx)
	if err != nil || len(sites) == 0 {
		return err
	}
	ids := make([]resource.ID, len(sites))
	for i, site := range sites {
		ids[i] = site.Holder
	}
	found, err := res.Retrieve(ctx, tx, everyRecord, ids...)
	if err != nil {
		return err
	}
	holders := make(map[resource.ID]string, len(found))
	for _, r := range found {
		holders[r.ID] = r.Name
	}
	for _, site := range sites {
		holder, ok := holders[site.Holder]
		if !ok {
			return errors.Newf("staged text site of %s names no record", site.Holder)
		}
		message, description := site.Report(holder)
		s := status.Status[any]{
			Name:        holder,
			Variant:     status.VariantWarning,
			Message:     message,
			Description: description,
			Time:        telem.Now(),
		}
		if err := w.Set(ctx, &s); err != nil {
			return err
		}
	}
	return nil
}

// renamedNames returns the name that each renamed channel and folder holds now, by
// resource ID.
func renamedNames(
	ctx context.Context,
	tx gorp.Tx,
	res *resource.Service,
	renames []channelv1.StagedRename,
) (map[resource.ID]string, error) {
	ids := make([]resource.ID, len(renames))
	for i, r := range renames {
		if r.ID.Type != resource.TypeChannel && r.ID.Type != resource.TypeGroup {
			return nil, errors.Newf(
				"staged rename of %s is not of a channel or a folder",
				r.ID,
			)
		}
		ids[i] = r.ID
	}
	found, err := res.Retrieve(ctx, tx, everyRecord, ids...)
	if err != nil {
		return nil, err
	}
	names := make(map[resource.ID]string, len(found))
	for _, r := range found {
		names[r.ID] = r.Name
	}
	for _, id := range ids {
		if _, ok := names[id]; !ok {
			return nil, errors.Newf("staged rename of %s names no record", id)
		}
	}
	return names, nil
}

// renameStatus returns the warning status that reports the rename r of a resource that
// now holds name.
func renameStatus(r channelv1.StagedRename, name string) (status.Status[any], error) {
	noun := "channel"
	if r.ID.Type == resource.TypeGroup {
		noun = "folder"
	}
	reason, err := renameReason(r, noun)
	if err != nil {
		return status.Status[any]{}, errors.Wrapf(err, "staged rename of %s", r.ID)
	}
	return status.Status[any]{
		Name:    name,
		Variant: status.VariantWarning,
		Message: "Renamed " + noun,
		Description: fmt.Sprintf(
			"The upgrade renamed %s %q to %q, because %s. Update each reference to "+
				"the old name outside Synnax.",
			noun,
			r.From,
			name,
			reason,
		),
		Time: telem.Now(),
	}, nil
}

// renameReason returns why the upgrade made the rename r of a noun.
func renameReason(r channelv1.StagedRename, noun string) (string, error) {
	switch r.Reason {
	case channelv1.ReasonInvalidBytes:
		return "the old name held bytes that are not valid text", nil
	case channelv1.ReasonSeparator:
		return "a '.' now separates the folders of a path, so a name cannot hold one", nil
	case channelv1.ReasonEmpty:
		return "the old name was empty", nil
	case channelv1.ReasonRepeat:
		if noun == "folder" {
			return "another folder beside it held the same name", nil
		}
		return "another channel in the same folder held the same name. Of those " +
			"channels, the one with the highest key kept the name, and text in Synnax " +
			"reads it. An older Core read any one of them by the name, in no fixed " +
			"order", nil
	case channelv1.ReasonClash:
		if noun == "folder" {
			return "a channel beside it held the same name", nil
		}
		return "a folder beside it held the same name", nil
	case channelv1.ReasonMetricsFolder:
		return fmt.Sprintf(
			"the Core keeps the top-level name %q for its metrics folder",
			channelv1.MetricsFolder,
		), nil
	case channelv1.ReasonModule:
		return fmt.Sprintf(
			"an Arc reads a member of the module %q, and a path through the folder "+
				"would now also name it",
			r.From,
		), nil
	default:
		return "", errors.Newf("unknown reason %d", r.Reason)
	}
}

// rangeAliasDropMigration deletes the range aliases that an upgraded store holds.
var rangeAliasDropMigration = migrate.Drop[string]("v62_drop_range_aliases", "Alias")

// taskNames returns the task names that the migrations of PagerDuty, Kafka, HTTP, and
// MQTT read.
func taskNames(
	svc *task.Service,
) func(context.Context, gorp.Tx, []task.Key) (map[task.Key]string, error) {
	return func(
		ctx context.Context,
		tx gorp.Tx,
		keys []task.Key,
	) (map[task.Key]string, error) {
		var tasks []task.Task
		if err := svc.NewRetrieve().
			Where(task.MatchKeys(keys...)).
			Entries(&tasks).
			Exec(ctx, tx); err != nil {
			return nil, err
		}
		return lo.SliceToMap(tasks, func(t task.Task) (task.Key, string) {
			return t.Key, t.Name
		}), nil
	}
}

// splitTask returns the config.SplitTask of the migrations that give each task one
// time.
func splitTask(svc *task.Service, statuses *status.Service) config.SplitTask {
	return func(
		ctx context.Context,
		tx gorp.Tx,
		from task.Key,
		count int,
	) ([]task.Key, error) {
		var old task.Task
		if err := svc.NewRetrieve().
			Where(task.MatchKeys(from)).
			Entry(&old).
			Exec(ctx, tx); err != nil {
			return nil, err
		}
		w := svc.NewWriter(tx).WithRenameIfTaken(true)
		keys := make([]task.Key, count)
		names := make([]string, count)
		for i := range count {
			t := task.Task{
				Rack:     old.Rack,
				Name:     fmt.Sprintf("%s (time %d)", old.Name, i+2),
				Type:     old.Type,
				Config:   msgpack.EncodedJSON{},
				Internal: old.Internal,
			}
			if err := w.Create(ctx, &t); err != nil {
				return nil, errors.Wrapf(err, "task %q", t.Name)
			}
			keys[i], names[i] = t.Key, t.Name
		}
		return keys, statuses.NewWriter(tx).Set(ctx, new(splitStatus(old.Name, names)))
	}
}

// splitStatus returns the warning status of the task name, whose upgrade created the
// tasks further.
func splitStatus(name string, further []string) status.Status[any] {
	created := "task " + strconv.Quote(further[0])
	if len(further) > 1 {
		created = "tasks " + strings.Join(lo.Map(further, func(n string, _ int) string {
			return strconv.Quote(n)
		}), ", ")
	}
	return status.Status[any]{
		Name:    name,
		Variant: status.VariantWarning,
		Message: "Split task by time",
		Description: fmt.Sprintf(
			"The task gave more than one time to the values of one read. A read now "+
				"stores all its values at one time, so the upgrade moved the values "+
				"with another time to the new %s. Start and stop each task on its "+
				"own. A script or a schematic that starts or stops task %q acts on "+
				"that task alone.",
			created,
			name,
		),
		Time: telem.Now(),
	}
}

// retiredChannelNames are the internal channels the Core announced ontology, range
// alias, legacy device, and calculation status changes on.
var retiredChannelNames = []string{
	"sy_ontology_resource_set",
	"sy_ontology_resource_delete",
	"sy_ontology_relationship_set",
	"sy_ontology_relationship_delete",
	"sy_range_alias_set",
	"sy_range_alias_delete",
	"sy_range_alias_action_set",
	"sy_device_action_set",
	"sy_device_set",
	"sy_device_delete",
	"sy_calculation_status",
	"sy_calculation_state",
}

// deleteRetiredChannels deletes the retired channels an upgraded store still holds. It
// keeps and logs one that another record references, such as a task.
func deleteRetiredChannels(
	ctx context.Context,
	ins alamos.Instrumentation,
	db *gorp.DB,
	ch *channel.Service,
) error {
	for _, name := range retiredChannelNames {
		err := db.WithTx(ctx, func(tx gorp.Tx) error {
			return ch.NewWriter(tx).DeleteManyByNames(ctx, []string{name}, true)
		})
		if restricted, ok := errors.AsType[gorp.RestrictError](err); ok {
			ins.L.Warn(
				"kept a retired channel that another record references",
				zap.String("name", name),
				zap.String(
					"holder", restricted.Holder.Table+" "+restricted.Holder.Key,
				),
			)
			continue
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// everyRecord admits each resource. A start migration has no subject, so it reads every
// record.
func everyRecord(resource.ID) bool { return true }
