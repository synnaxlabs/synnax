// Copyright 2026 Synnax Labs, Inc.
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
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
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
				noun := strings.ReplaceAll(string(r.Member.Type), "_", " ")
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

// newArcTextMigration returns the migration that writes the new name of each renamed
// channel into the text of each Arc and into the function bodies of each graph
// (channelv1.TextRename), read with cfg as a v0.62 Core read it. It runs before
// newRenameReport deletes the staged renames, and before anything compiles an Arc.
func newArcTextMigration(cfg parser.Config) gorp.Migration {
	return migrate.New(
		"v63_rename_arc_channels",
		func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
			var channels []channel.Channel
			if err := gorp.BindValues(gorp.NewRetrieve[channel.Key, *channel.Channel](), &channels).
				Exec(ctx, tx); err != nil {
				return err
			}
			texts := make(map[channel.Key]channelv1.TextChannel, len(channels))
			for _, c := range channels {
				texts[c.Key()] = channelv1.TextChannel{
					Name:     c.Name,
					DataType: c.DataType,
				}
			}
			renames, err := channelv1.TextRename(tx, texts)
			if err != nil || renames == nil {
				return err
			}
			w := channelv1.Rewriter{
				Renames: renames,
				Config:  cfg,
				Ambient: storedArcSymbols(),
			}
			var arcs []arc.Arc
			if err := gorp.BindValues(gorp.NewRetrieve[arc.Key, *arc.Arc](), &arcs).
				Exec(ctx, tx); err != nil {
				return err
			}
			var changed []arc.Arc
			for _, a := range arcs {
				b := a.Base()
				stage := func(src channelv1.Source, res channelv1.Result) error {
					return channelv1.StageKept(
						ctx,
						tx,
						a.ResourceID(),
						src.Function,
						res,
					)
				}
				renamed, err := arc.RewriteSource(ctx, w, a.Type(), &b.Source, stage)
				if err != nil {
					return err
				}
				if renamed {
					a.SetBase(b)
					changed = append(changed, a)
				}
			}
			return gorp.WrapWriter[arc.Key, *arc.Arc](
				tx,
			).Set(ctx, lo.ToSlicePtr(changed)...)
		},
	)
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

// newModuleClashMigration returns the migration that renames each top-level channel
// folder through which a stored Arc reads a module member: the folder is named like the
// module and holds a channel named like the member, so the path would also name the
// member. The folder takes the first free suffix among the top-level channels and
// folders, and the rename is staged (StageRename). It reads each text with cfg as a
// v0.62 Core read it, so it runs before the Arc text pass.
func newModuleClashMigration(cfg parser.Config) gorp.Migration {
	return migrate.New(
		"v63_module_clashes",
		func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
			reads, err := moduleReads(ctx, tx, cfg)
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
}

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
	cfg parser.Config,
) (map[string]set.Set[string], error) {
	var arcs []arc.Arc
	if err := gorp.BindValues(gorp.NewRetrieve[arc.Key, *arc.Arc](), &arcs).
		Exec(ctx, tx); err != nil {
		return nil, err
	}
	ambient := storedArcSymbols()
	reads := make(map[string]set.Set[string])
	for _, a := range arcs {
		for _, src := range storedTexts(a.Type(), a.Base().Source) {
			names, err := channelv1.ModuleReads(src, cfg, ambient)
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

// storedTexts returns each stored text of src, the source of an Arc of type t.
func storedTexts(t arc.Type, src arc.Source) []channelv1.Source {
	switch v := src.Variant.(type) {
	case arc.TextSource:
		return []channelv1.Source{
			{Text: v.Text.Materialize().Raw, Form: arc.TextForm(t)},
		}
	case arc.GraphSource:
		texts := make([]channelv1.Source, len(v.Graph.Functions))
		for i, f := range v.Graph.Functions {
			texts[i] = channelv1.Source{Text: f.Body.Raw, Form: channelv1.FormBody}
		}
		return texts
	}
	return nil
}

// newRenameReport returns a migration that writes a warning status for each rename that
// the name and clash passes staged and for each channel name that the text passes left
// as it was, and then deletes both.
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
			if err := channelv1.ClearTextSites(ctx, tx); err != nil {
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
// text passes left on the old name of a renamed channel, or without the quotes that its
// name needs (channelv1.StagedTextSites).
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
		s := textSiteStatus(site, holder)
		if err := w.Set(ctx, &s); err != nil {
			return err
		}
	}
	return nil
}

// textSiteStatus returns the warning status that reports site in the text of the
// resource named holder.
func textSiteStatus(site channelv1.TextSite, holder string) status.Status[any] {
	noun := "calculated channel"
	if site.Holder.Type == resource.TypeArc {
		noun = "Arc"
	}
	if site.Function != "" {
		noun = fmt.Sprintf("function %q of %s", site.Function, noun)
	}
	why, fix := "the text does not parse, or its names do not bind",
		"Edit the text so that it reads the channel."
	switch {
	case site.Captured:
		why = "a symbol that the text declares later also holds that name"
		fix = "To use the symbol, declare it above that line. To use the channel, " +
			"rename the symbol, then write the new name, or its path when the " +
			"channel is in a folder."
	case site.BesideCapture:
		why = "the upgrade keeps a whole text when a symbol that it declares holds " +
			"the name of one of its reads"
	}
	if site.Name == site.NewName {
		return status.Status[any]{
			Name:    holder,
			Variant: status.VariantWarning,
			Message: "Kept a channel name without quotes in text",
			Description: fmt.Sprintf(
				"The text of %s %q uses channel %q without quotes at line %d, column "+
					"%d. The upgrade did not add them, because %s. To use the channel, "+
					"write %s there, or its path when the channel is in a folder.",
				noun,
				holder,
				site.Name,
				site.Line,
				site.Column+1,
				why,
				parser.QuotePath(site.Name),
			),
			Time: telem.Now(),
		}
	}
	return status.Status[any]{
		Name:    holder,
		Variant: status.VariantWarning,
		Message: "Kept an old channel name in text",
		Description: fmt.Sprintf(
			"The upgrade renamed channel %q to %q, but the text of %s %q still reads "+
				"the old name at line %d, column %d, because %s. %s",
			site.Name,
			site.NewName,
			noun,
			holder,
			site.Line,
			site.Column+1,
			why,
			fix,
		),
		Time: telem.Now(),
	}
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

// retiredChannelNames are the internal channels the Core announced ontology, range
// alias, and legacy device changes on.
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
}

// deleteRetiredChannels deletes the retired channels an upgraded store still holds. It
// does nothing when none exist.
func deleteRetiredChannels(
	ctx context.Context,
	db *gorp.DB,
	ch *channel.Service,
) error {
	return db.WithTx(ctx, func(tx gorp.Tx) error {
		return ch.NewWriter(tx).
			DeleteManyByNames(ctx, retiredChannelNames, true)
	})
}

// everyRecord admits each resource. A start migration has no subject, so it reads every
// record.
func everyRecord(resource.ID) bool { return true }
