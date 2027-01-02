// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package arc stores Arc programs and deploys them to racks as tasks. It also gives
// editors language support and collaborative editing for Arc text.
package arc

import (
	"context"
	"io"
	"net/url"
	"slices"
	"strings"
	"sync"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/lsp"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/symbol"
	arctext "github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/arc/drift"
	"github.com/synnaxlabs/synnax/pkg/service/arc/folder"
	"github.com/synnaxlabs/synnax/pkg/service/arc/program"
	"github.com/synnaxlabs/synnax/pkg/service/arc/ranges"
	arcstatus "github.com/synnaxlabs/synnax/pkg/service/arc/status"
	taskversions "github.com/synnaxlabs/synnax/pkg/service/arc/task/versions"
	"github.com/synnaxlabs/synnax/pkg/service/arc/versions"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/debounce"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	xio "github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/lifetime"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/service"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/stamp"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"go.lsp.dev/uri"
	"go.uber.org/zap"
	"golang.org/x/sync/errgroup"
)

// ServiceConfig is the configuration for opening a Arc service.
type ServiceConfig struct {
	// DB is the database that the Arc service will store Arcs in.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Table stores the Arcs. The caller opens it, and closes it after the Service.
	//
	// [REQUIRED]
	Table *Table
	// Channel is used for retrieving channel information from the cluster.
	//
	// [REQUIRED]
	Channel *channel.Service
	// Group reports the changes to channel folders, which change the channels that the
	// paths in an open editor name.
	//
	// [REQUIRED]
	Group *group.Service
	// Task is used for creating and deleting the tasks that deploy Arcs to racks.
	//
	// [REQUIRED]
	Task *task.Service
	// MatchTasks returns a filter for the tasks that run any of the Arcs with keys.
	//
	// [REQUIRED]
	MatchTasks func(arcs ...Key) task.Filter
	// Status reads whether an Arc's task is running before an undeploy, and holds the
	// warnings that an import of an older file writes.
	//
	// [REQUIRED]
	Status *status.Service
	// Calculation reads the calculation of a channel whose expression an editor opens.
	//
	// [REQUIRED]
	Calculation *calculation.Service
	// Signals is used to broadcast collaborative-edit actions to the cluster.
	//
	// [OPTIONAL] - Defaults to nil.
	Signals *signals.Provider
	// ImEx is the import/export registry the Arc service registers itself with as the
	// exporter for Arc resources during OpenService.
	//
	// [REQUIRED]
	ImEx *imex.Service
	// ImportRetired returns the index channels of v0.62 that the texts of an Arc of a
	// v0.62 file can still name, for its import.
	//
	// [OPTIONAL] - Defaults to nil, which moves no Arc off an index channel.
	ImportRetired func(
		ctx context.Context,
		tx gorp.Tx,
		a Arc,
		opts imex.ImportOptions,
	) (RetiredIndexes, error)
	// TextSweepQuiescence is how long an Arc's text must go unedited before its
	// tombstoned characters become eligible to be reclaimed.
	//
	// [OPTIONAL] - Defaults to 5 seconds
	TextSweepQuiescence telem.TimeSpan
	// TextSweepThreshold is the number of tombstoned characters that must accumulate
	// before a sweep is broadcast.
	//
	// [OPTIONAL] - Defaults to 128.
	TextSweepThreshold int
	// TaskSyncDebounce is the trailing delay between an edit and the rewrite of the
	// Arc's task config, so a burst of edits produces one rewrite.
	//
	// [OPTIONAL] - Defaults to 500 milliseconds.
	TaskSyncDebounce telem.TimeSpan
	// LocalChannelLimit is the most program-local channels that the Arc's own program
	// can have, not counting imported modules. Each top-level variable takes one. It
	// must be at most symbol.DefaultLocalChannelLimit.
	//
	// [OPTIONAL] - Defaults to symbol.DefaultLocalChannelLimit.
	LocalChannelLimit int
	// Now returns the current cluster time. It gates the text sweeper's quiescence
	// check and is injectable for testing.
	//
	// [OPTIONAL] - Defaults to telem.Now.
	Now func() telem.TimeStamp
	// Compile compiles the source of an automation against root. It is injectable for
	// testing.
	//
	// [OPTIONAL] - Defaults to compiling the text or graph of the automation.
	Compile func(
		ctx context.Context,
		automation AutomationArc,
		root *symbol.Symbol,
	) (arc.Program, error)
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL] - Defaults to noop instrumentation.
	alamos.Instrumentation
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.DB = override.Nil(c.DB, other.DB)
	c.Table = override.Nil(c.Table, other.Table)
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.Channel = override.Nil(c.Channel, other.Channel)
	c.Group = override.Nil(c.Group, other.Group)
	c.Task = override.Nil(c.Task, other.Task)
	c.MatchTasks = override.Nil(c.MatchTasks, other.MatchTasks)
	c.Status = override.Nil(c.Status, other.Status)
	c.Calculation = override.Nil(c.Calculation, other.Calculation)
	c.Signals = override.Nil(c.Signals, other.Signals)
	c.ImEx = override.Nil(c.ImEx, other.ImEx)
	c.ImportRetired = override.Nil(c.ImportRetired, other.ImportRetired)
	c.TextSweepQuiescence = override.Numeric(
		c.TextSweepQuiescence,
		other.TextSweepQuiescence,
	)
	c.TextSweepThreshold = override.Numeric(
		c.TextSweepThreshold,
		other.TextSweepThreshold,
	)
	c.TaskSyncDebounce = override.Numeric(c.TaskSyncDebounce, other.TaskSyncDebounce)
	c.LocalChannelLimit = override.Numeric(c.LocalChannelLimit, other.LocalChannelLimit)
	c.Now = override.Nil(c.Now, other.Now)
	c.Compile = override.Nil(c.Compile, other.Compile)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("table", c.Table)
	v.NotNil("channel", c.Channel)
	v.NotNil("group", c.Group)
	v.NotNil("task", c.Task)
	v.NotNil("match_tasks", c.MatchTasks)
	v.NotNil("status", c.Status)
	v.NotNil("calculation", c.Calculation)
	v.NotNil("imex", c.ImEx)
	v.Positive("task_sync_debounce", c.TaskSyncDebounce)
	v.Positive("local_channel_limit", c.LocalChannelLimit)
	v.LessThanEq(
		"local_channel_limit",
		c.LocalChannelLimit,
		symbol.DefaultLocalChannelLimit,
	)
	return v.Error()
}

// Service is the primary service for retrieving and modifying arcs from Synnax.
type Service struct {
	table   *gorp.Table[Key, *Arc]
	indexes indexes
	// drifts stores what changed in each deployed automation since its deploy.
	drifts *gorp.Table[drift.Key, *drift.Record]
	// params returns the channel params of each standard flow function.
	params      func() channelParams
	channelRefs channelReferences
	closer      xio.MultiCloser
	guard       lifetime.Guard
	cfg         ServiceConfig
	// folders stores the folders below root.
	folders *folder.Table
	// root is the folder that holds every Arc.
	root folder.Key
	// reserved holds the standard module names, which no entry of root may take.
	reserved set.Set[string]
	state    *actions.State[Key, Action]
	sweeper  textSweeper
	written  *stamp.Set[Key]
	taskSync *debounce.Keyed[syncKey]
	// resyncs and deletes hold the Arcs that a transaction changed and deleted.
	// followCommit reads them once the transaction commits. resyncs holds an Arc until
	// its channel lists are those of its source.
	resyncs *unsynced
	deletes *gorp.Attachment[Key]
	// editedModules holds the modules whose program a transaction changed. followCommit
	// resyncs their importers. It holds a module until resyncs holds its importers.
	editedModules *unsynced
	// importerSync schedules a resync of every importer of an edited module.
	importerSync *debounce.Keyed[Key]
	// pathChanges marks each transaction that may change which module an import path
	// names. followCommit then triggers pathSync to resync each Arc with an import.
	pathChanges *gorp.Attachment[struct{}]
	pathSync    *debounce.Keyed[struct{}]
	// folderState holds the actions that change folders.
	folderState *actions.State[folder.Key, folder.Action]
}

// checkedScope is what the compile of one Arc reads.
type checkedScope struct {
	root *symbol.Symbol
	// guard checks the bare names of the text for the kept channels, the lists of the
	// Arc (resolver.BareGuard).
	guard *resolver.BareGuard
	// named gets each channel that the text of the Arc names, and none that only a
	// module names.
	named set.Set[channel.Key]
}

// checkedRoot builds the production analysis root: the STL, status, and ranges modules,
// and the channels and the user modules below Arcs that the Arc with base, which the
// root compiles, sees. The root looks up channels and modules in snap and records each
// lookup in lookups. A root resolves each channel name and module the same way for its
// lifetime, so build one per compile.
func (s *Service) checkedRoot(
	ctx context.Context,
	snap gorp.Snapshot,
	lookups *resolver.Lookups,
	base Base,
	view unitView,
) (checkedScope, error) {
	channels := func(units []channel.UnitUse) symbol.Resolver {
		units = view.changes.Uses(units)
		return readOnlyTimes{
			Resolver: resolver.WithChanges(
				resolver.NewChecked(
					s.cfg.Channel, snap, base.Project, lookups, units...,
				),
				view.changes,
				units...,
			),
			calculations: s.cfg.Calculation,
			snap:         snap,
		}
	}
	var opts []symbol.RootOption
	if view.reported {
		opts = append(opts, symbol.WithConversionsReported())
	}
	guard, err := resolver.NewBareGuard(
		ctx,
		s.cfg.Channel,
		snap,
		lookups,
		channels(base.Units),
		slices.Concat(base.Reads, base.Writes),
		nil,
	)
	if err != nil {
		return checkedScope{}, err
	}
	named := &namedChannels{Resolver: guard, keys: make(set.Set[channel.Key])}
	root := s.newRoot(
		named,
		s.checkedModuleSource(snap, lookups, base.Project, channels),
		nil,
		standardSymbols,
		true,
		opts...,
	)
	guard.Bind(root)
	return checkedScope{root: root, guard: guard, named: named.keys}, nil
}

// newRoot builds a root that resolves its channel names with channels and reads the
// modules that it imports from source. With hidden, its diagnostics name no channel
// that its text does not, for a root whose channels are not only those that the reader
// of the diagnostics may see.
func (s *Service) newRoot(
	channels symbol.Resolver,
	source func(context.Context, string) (arctext.Module, error),
	paths func(context.Context) ([]string, error),
	ambient func() []*symbol.Symbol,
	hidden bool,
	opts ...symbol.RootOption,
) *symbol.Symbol {
	return symbol.NewRoot(channels, ambient(), append([]symbol.RootOption{
		symbol.WithModules(newLoader(source, paths, ambient, hidden)),
		symbol.WithLocalChannelLimit(s.cfg.LocalChannelLimit),
		symbol.WithChannelNamesHidden(hidden),
	}, opts...)...)
}

// newLoader returns a loader of the modules that source reads, for one root of newRoot.
func newLoader(
	source func(context.Context, string) (arctext.Module, error),
	paths func(context.Context) ([]string, error),
	ambient func() []*symbol.Symbol,
	hidden bool,
) *arctext.Loader {
	return arctext.NewLoader(arctext.LoaderConfig{
		Source:             source,
		Paths:              paths,
		Ambient:            ambient,
		ChannelNamesHidden: hidden,
	})
}

func standardSymbols() []*symbol.Symbol { return ambientSymbols(stl.NewSymbols()) }

// ambientSymbols returns std and the symbols that the Core adds to it.
func ambientSymbols(std []*symbol.Symbol) []*symbol.Symbol {
	return slices.Concat(
		std,
		arcstatus.NewSymbols(),
		program.NewSymbols(),
		ranges.NewSymbols(),
	)
}

// LSPConfig configures the language server of one editor session.
type LSPConfig struct {
	// Allowed reads the access of the subject of the session and returns whether the
	// subject can retrieve a record. The server calls it once for each analysis.
	Allowed func(context.Context) (func(resource.ID) bool, error)
	// Rename renames the channel with key to name when an editor renames it.
	Rename func(ctx context.Context, key channel.Key, name string) error
}

// Validate returns a validation error if Allowed or Rename is nil.
func (c LSPConfig) Validate() error {
	v := validate.New()
	v.NotNil("allowed", c.Allowed)
	v.NotNil("rename", c.Rename)
	return v.Error()
}

// NewLSP opens the language server of one editor session. The server treats the
// channels and modules that the subject cannot retrieve as unknown names. NewLSP
// returns a validation error if cfg is not valid.
func (s *Service) NewLSP(cfg LSPConfig) (*lsp.Server, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return lsp.New(lsp.Config{
		Instrumentation: s.cfg.Child("lsp"),
		NewRoot:         func() *symbol.Symbol { return s.newLSPRoot(cfg.Allowed) },
		NewDocumentRoot: func(
			ctx context.Context,
			doc uri.URI,
		) (*symbol.Symbol, lsp.Check, error) {
			return s.newDocumentRoot(ctx, cfg.Allowed, doc)
		},
		OnRename: func(
			ctx context.Context,
			sym *symbol.Symbol,
			_,
			newName string,
		) error {
			if sym.Kind != symbol.KindChannel {
				return nil
			}
			return cfg.Rename(ctx, channel.Key(sym.ID), newName)
		},
		OnExternalChange: observe.Merge[struct{}](
			observe.Translator[gorp.TxReader[channel.Key, *channel.Channel], struct{}]{
				Observable: s.cfg.Channel.Observe(),
				Translate: func(
					context.Context,
					gorp.TxReader[channel.Key, *channel.Channel],
				) (struct{}, bool) {
					return struct{}{}, true
				},
			},
			observe.Translator[gorp.TxReader[Key, *Arc], struct{}]{
				Observable: s.table.Observe(),
				Translate:  moduleChanged,
			},
			observe.Translator[gorp.TxReader[folder.Key, *folder.Folder], struct{}]{
				Observable: s.folders.Observe(),
				Translate: func(
					context.Context,
					gorp.TxReader[folder.Key, *folder.Folder],
				) (struct{}, bool) {
					return struct{}{}, true
				},
			},
			observe.Translator[gorp.Commit, struct{}]{
				Observable: s.cfg.DB.Observe(),
				Translate:  s.channelFolderUpdated,
			},
			observe.Translator[gorp.Commit, struct{}]{
				Observable: s.cfg.DB.Observe(),
				Translate:  projectChanged,
			},
			observe.Translator[gorp.Commit, struct{}]{
				Observable: s.cfg.DB.Observe(),
				Translate:  unitsChanged,
			},
		),
	})
}

// channelFolderUpdated reports whether c updates a channel folder. A rename or a move
// of a folder changes the channel that each path through it names.
func (s *Service) channelFolderUpdated(
	_ context.Context,
	c gorp.Commit,
) (struct{}, bool) {
	for chg := range s.cfg.Group.Changes(c) {
		if chg.Kind == gorp.ChangeUpdate && chg.Value.Scope == resource.TypeChannel {
			return struct{}{}, true
		}
	}
	return struct{}{}, false
}

// moduleChanged reports whether any change in r touches a module, whose importers'
// diagnostics may now differ.
func moduleChanged(_ context.Context, r gorp.TxReader[Key, *Arc]) (struct{}, bool) {
	for c := range r {
		if c.Kind == gorp.ChangeDelete || c.Value.Type() == TypeModule {
			return struct{}{}, true
		}
	}
	return struct{}{}, false
}

// unitsChanged reports whether c makes an Arc or a calculation ignore the unit of a
// channel, or stop ignoring it.
func unitsChanged(_ context.Context, c gorp.Commit) (struct{}, bool) {
	// The links to the channels that a program reads and writes have a tag.
	isUnit := func(l gorp.Link) bool {
		return l.Target.Table == string(resource.TypeChannel) && l.Tag == 0
	}
	changed := slices.ContainsFunc(c.Changes, func(chg gorp.Change) bool {
		return (chg.Record.Table == tableName ||
			chg.Record.Table == string(resource.TypeCalculation)) &&
			chg.Kind == gorp.ChangeUpdate &&
			(slices.ContainsFunc(chg.Added, isUnit) ||
				slices.ContainsFunc(chg.Removed, isUnit))
	})
	return struct{}{}, changed
}

// projectChanged reports whether c moves an Arc into or out of a project, which changes
// the modules that its text sees.
func projectChanged(_ context.Context, c gorp.Commit) (struct{}, bool) {
	toProject := func(l gorp.Link) bool {
		return l.Target.Table == string(resource.TypeProject)
	}
	moved := slices.ContainsFunc(c.Changes, func(chg gorp.Change) bool {
		return chg.Record.Table == tableName && chg.Kind == gorp.ChangeUpdate &&
			(slices.ContainsFunc(chg.Added, toProject) ||
				slices.ContainsFunc(chg.Removed, toProject))
	})
	return struct{}{}, moved
}

// newLSPRoot builds a root that reads the DB with no snapshot, since the LSP analyzes
// outside any scope the Core holds. It hides the records that allowed rejects and the
// channels and modules of every project.
func (s *Service) newLSPRoot(
	allowed func(context.Context) (func(resource.ID) bool, error),
) *symbol.Symbol {
	access := newReadAccess(allowed)
	channels := s.lspChannels(access, nil)
	return s.lspRoot(access, channels(nil), channels, nil)
}

// lspChannels returns the resolvers of the channels that access allows and that a
// program of the project reader can name.
func (s *Service) lspChannels(access *readAccess, reader *project.Key) unitChannels {
	return func(units []channel.UnitUse) symbol.Resolver {
		return resolver.NewConsistent(readOnlyTimes{
			Resolver: resolver.NewSubject(
				s.cfg.Channel, s.cfg.DB, reader, access.predicate, units...,
			),
			calculations: s.cfg.Calculation,
			snap:         s.cfg.DB,
		})
	}
}

// lspRoot builds the root of an LSP analysis for access, which resolves channel names
// with channels, and those of each module that it imports with modules, and sees the
// modules that a program of the project reader sees.
func (s *Service) lspRoot(
	access *readAccess,
	channels symbol.Resolver,
	modules unitChannels,
	reader *project.Key,
	opts ...symbol.RootOption,
) *symbol.Symbol {
	return s.newRoot(
		channels,
		s.moduleSource(s.cfg.DB, reader, modules, access.readable()),
		s.modulePaths(reader, access.allows),
		standardSymbols,
		false,
		opts...,
	)
}

// newDocumentRoot builds the root and the check of each analysis of the document at
// doc. When doc names a stored Arc, or the output channel of a calculation, that the
// subject can retrieve, the check refuses what the stored compile refuses
// (resolver.BareGuard) and warns of each place that the units it ignores would change,
// and the root sees the channels and modules that the record sees. When doc names a
// project or a channel folder that the subject can retrieve, the
// root sees what a new record there sees. Any other document gets the root of
// newLSPRoot and no check.
func (s *Service) newDocumentRoot(
	ctx context.Context,
	allowed func(context.Context) (func(resource.ID) bool, error),
	doc uri.URI,
) (*symbol.Symbol, lsp.Check, error) {
	access := newReadAccess(allowed)
	edited, ok, err := s.retrieveEdited(ctx, access, doc)
	if err != nil {
		return nil, nil, err
	}
	channels := s.lspChannels(access, edited.project)
	if !ok {
		return s.lspRoot(access, channels(nil), channels, nil), nil, nil
	}
	reported := func(units []channel.UnitUse) *symbol.Symbol {
		return s.lspRoot(
			access,
			channels(units),
			channels,
			edited.project,
			symbol.WithConversionsReported(),
		)
	}
	predicate, err := access.predicate(ctx)
	if err != nil {
		return nil, nil, err
	}
	guard, err := resolver.NewBareGuard(
		ctx,
		s.cfg.Channel,
		s.cfg.DB,
		new(resolver.Lookups),
		channels(edited.units),
		edited.kept,
		predicate,
	)
	if err != nil {
		return nil, nil, err
	}
	root := s.lspRoot(access, guard, channels, edited.project)
	guard.Bind(root)
	return root, func(ctx context.Context, a lsp.Analysis) error {
		if err := guard.Check(ctx, a.Locate); err != nil {
			return err
		}
		return unitWarnings(
			edited.units,
			func(units []channel.UnitUse) diagnostics.Diagnostics {
				return a.Analyze(reported(units))
			},
		)
	}, nil
}

// edited is what the analysis of a document reads from the stored record that the
// document edits, or from the place of a new record.
type edited struct {
	// kept holds the channels that the last compile of the record used.
	kept []channel.Key
	// units holds the units that the record names for its channels.
	units []channel.UnitUse
	// project is the project of an Arc, of the output of a calculation, or of the
	// place.
	project *project.Key
}

// retrieveEdited returns the record that the document at doc edits, or the place of the
// new record that it is for, and false when doc names nothing that access allows.
func (s *Service) retrieveEdited(
	ctx context.Context,
	access *readAccess,
	doc uri.URI,
) (edited, bool, error) {
	id, ok := documentResource(doc)
	if !ok {
		return edited{}, false, nil
	}
	if id.Type == resource.TypeArc {
		if key, err := resource.ParseUUIDKey(id); err == nil {
			return s.retrieveEditedArc(ctx, access, key)
		}
	}
	if id.Type == resource.TypeChannel {
		if key, err := channel.ParseKey(id.Key); err == nil {
			return s.retrieveEditedCalculation(ctx, access, key)
		}
	}
	if id.Type == resource.TypeProject || id.Type == resource.TypeGroup {
		if key, err := resource.ParseUUIDKey(id); err == nil {
			return s.retrieveEditedPlace(ctx, access, id, key)
		}
	}
	return edited{}, false, nil
}

// retrieveEditedPlace returns the project of a new channel in place, the project or
// folder with key. It returns false when access refuses place, or when no channel can
// be there.
func (s *Service) retrieveEditedPlace(
	ctx context.Context,
	access *readAccess,
	place resource.ID,
	key uuid.UUID,
) (edited, bool, error) {
	allowed, err := access.allows(ctx, place)
	if err != nil || !allowed {
		return edited{}, false, err
	}
	if place.Type == resource.TypeProject {
		return edited{project: &key}, true, nil
	}
	p, err := project.GroupProject(ctx, s.cfg.DB, &key, resource.TypeChannel)
	if errors.Is(err, validate.ErrValidation) {
		return edited{}, false, nil
	}
	return edited{project: p}, err == nil, err
}

// documentResource returns the resource that the document at doc edits, which the first
// segment of its path names. It returns false when the segment names none.
func documentResource(doc uri.URI) (resource.ID, bool) {
	u, err := url.Parse(string(doc))
	if err != nil {
		return resource.ID{}, false
	}
	first, _, _ := strings.Cut(strings.TrimPrefix(u.Path, "/"), "/")
	id, err := resource.ParseID(first)
	return id, err == nil
}

// retrieveEditedArc returns the reads, writes, and units of the Arc with key, and its
// project. It returns false when no Arc that access allows has the key.
func (s *Service) retrieveEditedArc(
	ctx context.Context,
	access *readAccess,
	key Key,
) (edited, bool, error) {
	var arcs []Arc
	if err := s.NewRetrieve().
		Where(MatchKeys(key)).
		Where(access.readable()).
		SkipMissingKeys().
		Entries(&arcs).
		Exec(ctx, s.cfg.DB); err != nil || len(arcs) == 0 {
		return edited{}, false, err
	}
	b := arcs[0].Base()
	return edited{
		kept:    slices.Concat(b.Reads, b.Writes),
		units:   b.Units,
		project: b.Project,
	}, true, nil
}

// retrieveEditedCalculation returns the reads and units of the calculation whose output
// is the channel with key, and the project of the output. It returns false when access
// refuses a retrieve of it or no calculation has that output.
func (s *Service) retrieveEditedCalculation(
	ctx context.Context,
	access *readAccess,
	output channel.Key,
) (edited, bool, error) {
	var calcs []calculation.Calculation
	if err := s.cfg.Calculation.NewRetrieve().
		Where(calculation.MatchOutputs(output)).
		Entries(&calcs).
		Exec(ctx, s.cfg.DB); err != nil || len(calcs) == 0 {
		return edited{}, false, err
	}
	allowed, err := access.predicate(ctx)
	if err != nil {
		return edited{}, false, err
	}
	if _, denied := s.cfg.Calculation.Denied(calcs[0], allowed); denied {
		return edited{}, false, nil
	}
	var ch channel.Channel
	if err = s.cfg.Channel.NewRetrieve().
		Where(channel.MatchKeys(output)).
		Entry(&ch).
		Exec(ctx, s.cfg.DB); err != nil {
		return edited{}, false, err
	}
	return edited{
		kept:    calcs[0].Reads,
		units:   calcs[0].Units,
		project: ch.Project,
	}, true, nil
}

// readAccess reads the access of an LSP subject at the first lookup of one root.
type readAccess struct {
	read    func(context.Context) (func(resource.ID) bool, error)
	once    sync.Once
	allowed func(resource.ID) bool
	err     error
}

// newReadAccess returns the readAccess of the subject whose access allowed reads.
func newReadAccess(
	allowed func(context.Context) (func(resource.ID) bool, error),
) *readAccess {
	return &readAccess{read: allowed}
}

// readable returns a filter for the Arcs that the subject can retrieve.
func (a *readAccess) readable() Filter {
	return Match(func(ctx gorp.Context, _ Retrieve, record *Arc) (bool, error) {
		return a.allows(ctx, record.ResourceID())
	})
}

// predicate returns whether the subject can retrieve a record.
func (a *readAccess) predicate(ctx context.Context) (func(resource.ID) bool, error) {
	a.once.Do(func() { a.allowed, a.err = a.read(ctx) })
	return a.allowed, a.err
}

func (a *readAccess) allows(ctx context.Context, id resource.ID) (bool, error) {
	allowed, err := a.predicate(ctx)
	if err != nil {
		return false, err
	}
	return allowed(id), nil
}

// Run resyncs the Arcs that commits change until ctx ends. A resync scheduled before
// Run starts runs when Run starts, and one scheduled after Run returns is dropped. A
// second Run, or a Run after Close, returns an error.
func (s *Service) Run(ctx context.Context) error {
	if err := s.guard.Begin(); err != nil {
		return err
	}
	defer s.guard.End()
	g, ctx := errgroup.WithContext(ctx)
	g.Go(func() error { return s.taskSync.Run(ctx) })
	g.Go(func() error { return s.importerSync.Run(ctx) })
	g.Go(func() error { return s.pathSync.Run(ctx) })
	return g.Wait()
}

// Close releases the resources of the Service. Call it after Run returns: while Run
// runs, Close returns an error and closes nothing.
func (s *Service) Close() error {
	if first, err := s.guard.Close(); !first || err != nil {
		return err
	}
	return s.closer.Close()
}

// NewFolderRetrieve opens a query for Arc folders.
func (s *Service) NewFolderRetrieve() folder.Retrieve {
	return s.folders.NewRetrieve()
}

// CompileProgram compiles the program of the automation with key, compiling again when
// a write changed what the compile read. It records nothing. A module is a validation
// error, and a source that does not compile returns its diagnostics.
func (s *Service) CompileProgram(ctx context.Context, key Key) (AutomationArc, error) {
	return resolver.RetryChanged(ctx, func() (AutomationArc, error) {
		return s.takeProgram(ctx, key, nil)
	})
}

// DeployProgram is CompileProgram for the Driver of driver, a rack, which takes the
// program to run the automation's task. When driver holds the task, it stores the
// program's channels as the automation's lists and as the task's deployed lists, in a
// write that checks the compile's reads.
func (s *Service) DeployProgram(
	ctx context.Context,
	key Key,
	driver rack.Key,
) (AutomationArc, error) {
	return resolver.RetryChanged(ctx, func() (AutomationArc, error) {
		return s.takeProgram(ctx, key, &driver)
	})
}

// takeProgram compiles the automation with key. When driver, the rack of the Driver
// that takes the program, is not nil, it records the program's channels in one
// transaction that checks the compile's reads.
func (s *Service) takeProgram(
	ctx context.Context,
	key Key,
	driver *rack.Key,
) (AutomationArc, error) {
	b, err := s.Build(ctx, key)
	if err != nil {
		return AutomationArc{}, err
	}
	automation, ok := b.entry.Variant.(AutomationArc)
	if !ok {
		return AutomationArc{}, validate.Errorf(
			"modules cannot be deployed independently. Import %q from an "+
				"automation instead.",
			b.entry.Base().Handle,
		)
	}
	if b.err != nil {
		return AutomationArc{}, b.err
	}
	automation.Program = &b.program
	automation.ProgramUnits = b.units.all
	if driver == nil {
		return automation, nil
	}
	if err = s.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		same, err := b.lookups.Unchanged(ctx, tx)
		if err != nil {
			return err
		}
		if !same {
			return resolver.ErrLookupsChanged
		}
		return s.recordDeploy(ctx, tx, b, *driver)
	}); err != nil {
		return AutomationArc{}, err
	}
	return automation, nil
}

// recordDeploy stores the channels of b, a build that the Driver of driver takes to
// run, as the lists of its automation and the deployed lists of the automation's task.
// The deployed lists hold a graph's node channels too, since the drift record holds no
// node configs. A driver that does not hold the task records nothing, and equal lists
// write nothing.
func (s *Service) recordDeploy(
	ctx context.Context,
	tx gorp.Tx,
	b Build,
	driver rack.Key,
) error {
	key := b.entry.Base().Key
	var tasks []task.Task
	if err := s.cfg.Task.NewRetrieve().
		Where(s.cfg.MatchTasks(key)).
		Entries(&tasks).
		Exec(ctx, tx); err != nil {
		return err
	}
	if len(tasks) == 0 || tasks[0].Rack == nil || *tasks[0].Rack != driver {
		return nil
	}
	var a Arc
	if err := gorp.BindValue(s.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Arc](key)), &a).
		Exec(ctx, tx); err != nil {
		return err
	}
	if err := s.NewWriter(tx).syncKeys(ctx, a.Base(), b); err != nil {
		return err
	}
	rec, err := s.NewWriter(tx).record(ctx, tasks[0].Key)
	if err != nil {
		return err
	}
	reads, writes := channelKeys(programChannels(b.program.IR, false))
	if slices.Equal(rec.Reads, reads) && slices.Equal(rec.Writes, writes) {
		return nil
	}
	rec.Reads, rec.Writes = reads, writes
	return s.drifts.NewCreate().Entry(&rec).Exec(ctx, tx)
}

// DanglingMigration returns the migration identified by key that clears, from each
// stored Arc, every channel whose key issued reports the Core never issued.
func (s *Service) DanglingMigration(key string, issued gorp.IssuedFunc) gorp.Migration {
	return s.table.IssuedDanglingMigration(key, issued)
}

// Build is a compile of an Arc that Service.Build makes outside any transaction. The
// zero Build holds no compile.
type Build struct {
	program arc.Program
	// loaded holds the path of each module that the compile loaded, at any depth.
	loaded []string
	// failed holds the path of each module that the compile failed to load, at any
	// depth.
	failed []string
	// err is the reason that the Arc does not compile.
	err error
	// reads and writes hold the channels that a compile that passed found, sorted.
	reads, writes []channel.Key
	// named holds the channels of the program that the text of the entry itself uses.
	named []channel.Key
	// units holds the unit that program takes each of its channels in.
	units programUnits
	// followed holds the entries of units that the Arc must drop, so that it stops
	// ignoring those units: a resync found that they change nothing, or the build is
	// from BuildWithUnits.
	followed []channel.UnitUse
	// entry is the Arc that the build compiled.
	entry Arc
	// lookups holds each read that the compile made, the read of the Arc included.
	lookups *resolver.Lookups
}

// Build compiles the automation with key, or analyzes the module with key, as
// resolver.CompileConsistent does, for TaskUpdate.Build. A source that does not compile
// is not an error, since the Build holds the failure. Build returns query.ErrNotFound
// when no Arc has key, and resolver.ErrLookupsChanged as CompileConsistent does.
func (s *Service) Build(ctx context.Context, key Key) (Build, error) {
	return s.build(ctx, key, nil)
}

// build is Build, and calls inspect with each build that passed, before it checks the
// lookups of the build. A nil inspect does nothing.
func (s *Service) build(
	ctx context.Context,
	key Key,
	inspect func(context.Context, gorp.Snapshot, *Build) error,
) (Build, error) {
	return resolver.CompileConsistent(ctx, s.cfg.DB, func(
		snap gorp.Snapshot,
		lookups *resolver.Lookups,
	) (Build, error) {
		b, err := s.buildIn(ctx, snap, lookups, key)
		if err != nil {
			return b, err
		}
		if b.err != nil {
			err = s.buildFailed(ctx, snap, &b)
		} else if inspect != nil {
			err = inspect(ctx, snap, &b)
		}
		return b, err
	})
}

// BuildWithUnits builds the Arc with key as Build does, but as if it read each channel
// in the unit of the channel. Writer.UpdateTask with the build makes the Arc do so from
// then on. BuildWithUnits returns an error wrapping validate.ErrValidation when the Arc
// does not compile with the units, and one wrapping query.ErrNotFound when it does not
// exist.
func (s *Service) BuildWithUnits(ctx context.Context, key Key) (Build, error) {
	return resolver.CompileConsistent(ctx, s.cfg.DB, func(
		snap gorp.Snapshot,
		lookups *resolver.Lookups,
	) (Build, error) {
		b, err := s.buildArc(ctx, snap, lookups, key, true)
		if err != nil {
			return Build{}, err
		}
		if b.err == nil {
			return b, nil
		}
		if err = s.buildFailed(ctx, snap, &b); err != nil {
			return Build{}, err
		}
		return Build{}, errors.Wrapf(
			validate.ErrValidation,
			"does not compile with the units of its channels: %s",
			b.err.Error(),
		)
	})
}

// buildIn builds the Arc with key against a root that reads snap and records each
// lookup in lookups.
func (s *Service) buildIn(
	ctx context.Context,
	snap gorp.Snapshot,
	lookups *resolver.Lookups,
	key Key,
) (Build, error) {
	return s.buildArc(ctx, snap, lookups, key, false)
}

// buildArc builds the Arc with key as buildIn does. With followed, it builds the Arc as
// if it ignored no unit.
func (s *Service) buildArc(
	ctx context.Context,
	snap gorp.Snapshot,
	lookups *resolver.Lookups,
	key Key,
	followed bool,
) (Build, error) {
	a, hash, err := s.retrieveHashed(ctx, snap, key)
	if err != nil {
		return Build{}, err
	}
	base := a.Base()
	s.recordArc(lookups, key, hash, base)
	b := Build{lookups: lookups}
	if followed {
		units := channel.FollowUnits(base.Units)
		b.followed = lo.Without(base.Units, units...)
		base.Units = units
		a.SetBase(base)
	}
	b.entry = a
	scope, err := s.checkedRoot(ctx, snap, lookups, base, unitView{})
	if err != nil {
		return Build{}, err
	}
	switch v := a.Variant.(type) {
	case AutomationArc:
		if err = s.buildAutomation(ctx, snap, scope, v, &b); err != nil {
			return Build{}, err
		}
	case ModuleArc:
		var analysis ir.IR
		analysis, b.err = s.analyzeModule(ctx, scope.root, v)
		b.failed = arctext.FailedPaths(scope.root)
		if b.err == nil {
			if b.err = scope.guard.Check(ctx, nil); b.err == nil {
				held := programChannels(analysis, false)
				b.reads, b.writes = channelKeys(held)
				// Only the programs that import the module use the names that it gives.
				b.named = named(scope.named, held[1:])
			}
		}
	}
	return b, nil
}

// buildAutomation compiles v, the automation of b, with scope into b, and builds its
// modules. b.err becomes the failure of the compile or of a module. It is also set when
// v and its modules take one channel in two units.
func (s *Service) buildAutomation(
	ctx context.Context,
	snap gorp.Snapshot,
	scope checkedScope,
	v AutomationArc,
	b *Build,
) error {
	var program arc.Program
	program, b.err = s.compileWith(ctx, scope.root, v)
	b.loaded = arctext.LoadedPaths(scope.root)
	b.failed = arctext.FailedPaths(scope.root)
	_, graph := v.Source.Variant.(GraphSource)
	held := programChannels(program.IR, graph)
	if b.err == nil && graph {
		b.err = scope.guard.CheckChannels(ctx, held)
	} else if b.err == nil {
		b.err = scope.guard.Check(ctx, nil)
	}
	reads, writes := channelKeys(held)
	used := held
	if graph {
		// The lists of a graph leave out the channels that its nodes hold, but the
		// program takes those in a unit too.
		used = programChannels(program.IR, false)
	}
	b.named = named(scope.named, used)
	if b.err == nil {
		texts, err := s.buildModules(ctx, snap, b)
		if err != nil {
			return err
		}
		if b.err == nil {
			usedReads, usedWrites := channelKeys(used)
			if b.units, err = s.checkedUnits(
				ctx, snap, b.lookups, slices.Concat(usedReads, usedWrites), texts,
			); err != nil {
				return err
			}
			b.err = b.units.conflict
		}
	}
	if b.err == nil {
		b.program, b.reads, b.writes = program, reads, writes
	} else {
		b.named = nil
	}
	return nil
}

// recordArc records in lookups the lookup of the Arc with key, which gave hash and
// base.
func (s *Service) recordArc(
	lookups *resolver.Lookups,
	key Key,
	hash string,
	base Base,
) {
	lookups.Record(func(ctx context.Context, snap gorp.Snapshot) (bool, error) {
		again, againHash, err := s.retrieveHashed(ctx, snap, key)
		if errors.Is(err, query.ErrNotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		next := again.Base()
		return againHash == hash && slices.Equal(next.Reads, base.Reads) &&
			slices.Equal(next.Writes, base.Writes) &&
			slices.Equal(next.Units, base.Units) &&
			sameProject(next.Project, base.Project), nil
	})
}

// buildModules builds each module that the compile of b loaded, as buildIn does, since
// the compile reads a module through the loader with no guard of the lists of the
// module, and with the modules that b sees: a Core-wide module that imports a module of
// a project fails here. b.err becomes the failure of the first module that does not
// build, named by its path. buildModules returns the text of b and of each module, and
// reads through snap and records each lookup in b.
func (s *Service) buildModules(
	ctx context.Context,
	snap gorp.Snapshot,
	b *Build,
) ([]programText, error) {
	moduleKey := s.checkedModuleKey(snap, b.lookups, b.entry.Base().Project)
	texts := append(make([]programText, 0, len(b.loaded)+1), b.text(""))
	for _, path := range b.loaded {
		key, err := moduleKey(ctx, path)
		if err != nil {
			return nil, err
		}
		m, err := s.buildIn(ctx, snap, b.lookups, key)
		if err != nil {
			return nil, err
		}
		if m.err != nil {
			b.err = errors.Wrapf(m.err, "module %q", path)
			break
		}
		texts = append(texts, m.text(path))
	}
	return texts, nil
}

// text returns the text of b in a program that imports it at the path module, or that b
// is itself when module is empty.
func (b Build) text(module string) programText {
	return programText{
		module:   module,
		units:    b.entry.Base().Units,
		channels: b.named,
	}
}

// buildFailed builds alone each module that the compile of b failed to load, as buildIn
// does. The compile reads a module through the loader with no guard of the lists of the
// module, so a module whose bare name reads a kept channel in a folder fails there as
// an unknown name. Alone, the guard of its lists refuses the bare name. b.err joins the
// failure of each module that does not build alone, named by its path, before its own.
// A path that holds no module is left out. buildFailed reads through snap and records
// each lookup in b.
func (s *Service) buildFailed(ctx context.Context, snap gorp.Snapshot, b *Build) error {
	moduleKey := s.checkedModuleKey(snap, b.lookups, b.entry.Base().Project)
	var failures []error
	for _, path := range b.failed {
		key, err := moduleKey(ctx, path)
		if err != nil {
			return err
		}
		if key == (Key{}) {
			continue
		}
		m, err := s.buildIn(ctx, snap, b.lookups, key)
		if err != nil {
			return err
		}
		if m.err != nil {
			failures = append(failures, errors.Wrapf(m.err, "module %q", path))
		}
	}
	b.err = errors.Join(append(failures, b.err)...)
	return nil
}

// checkedModuleKey returns a read of the key of the module that a program of the
// project reader sees at an import path through snap, or the zero Key when it sees
// none. It records each read in lookups.
func (s *Service) checkedModuleKey(
	snap gorp.Snapshot,
	lookups *resolver.Lookups,
	reader *project.Key,
) func(context.Context, string) (Key, error) {
	return resolver.CheckedRead(
		snap,
		lookups,
		func(ctx context.Context, snap gorp.Snapshot, path string) (Key, error) {
			a, err := s.retrieveArc(ctx, snap, reader, path)
			if errors.Is(err, symbol.ErrModuleNotFound) {
				return Key{}, nil
			}
			if err != nil {
				return Key{}, err
			}
			if a.Type() != TypeModule {
				return Key{}, nil
			}
			return a.Base().Key, nil
		},
		func(a, b Key) bool { return a == b },
	)
}

// programChannels returns the channels of each node, function, declared stage and
// sequence, and top-level name for a channel of program. For a graph, only its
// functions and declarations count: the node configs reference their own channels.
func programChannels(program ir.IR, graph bool) []types.Channels {
	// A body or a name for a channel that no line uses has no node, so its symbol holds
	// its channels.
	var bodies []*symbol.Symbol
	names := types.NewChannels()
	if program.Symbols != nil {
		for _, s := range program.Symbols.Children() {
			if s.IsTemplate() {
				bodies = append(bodies, s)
			} else if s.Type.Kind == types.KindChan && s.SourceID != nil {
				names.Read[uint32(*s.SourceID)] = s.Name
			}
		}
	}
	held := make(
		[]types.Channels,
		0,
		len(program.Nodes)+len(program.Functions)+len(bodies)+1,
	)
	held = append(held, names)
	if !graph {
		for i := range program.Nodes {
			held = append(held, program.Nodes[i].Channels)
		}
	}
	for i := range program.Functions {
		held = append(held, program.Functions[i].Channels)
	}
	for _, b := range bodies {
		held = append(held, b.Channels)
	}
	return held
}

// channelKeys returns the channels that held read and write, each sorted with no
// repeats.
func channelKeys(held []types.Channels) (reads, writes []channel.Key) {
	reads = collectKeys(held, func(c types.Channels) map[uint32]string {
		return c.Read
	})
	writes = collectKeys(held, func(c types.Channels) map[uint32]string {
		return c.Write
	})
	return reads, writes
}

// collectKeys returns the keys of the map that pick takes from each of held, sorted
// with no repeats, in one allocation, or nil when it finds none. The map of a function
// also holds the slot of each channel parameter that its body reads or writes, under a
// key with a zero lease that no channel has. collectKeys leaves those out.
func collectKeys(
	held []types.Channels,
	pick func(types.Channels) map[uint32]string,
) []channel.Key {
	n := 0
	for _, c := range held {
		n += len(pick(c))
	}
	keys := make([]channel.Key, 0, n)
	for _, c := range held {
		keys = appendChannelKeys(keys, pick(c))
	}
	if len(keys) == 0 {
		return nil
	}
	slices.Sort(keys)
	return slices.Compact(keys)
}

func appendChannelKeys(keys []channel.Key, held map[uint32]string) []channel.Key {
	for k := range held {
		if key := channel.Key(k); key.Lease() != 0 {
			keys = append(keys, key)
		}
	}
	return keys
}

// retrieveHashed returns the Arc with key in snap and the hash of its content.
func (s *Service) retrieveHashed(
	ctx context.Context,
	snap gorp.Snapshot,
	key Key,
) (Arc, string, error) {
	var a Arc
	if err := gorp.BindValue(s.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Arc](key)), &a).
		Exec(ctx, snap); err != nil {
		return Arc{}, "", err
	}
	hash, err := Hash(a.Base())
	if err != nil {
		return Arc{}, "", err
	}
	return a, hash, nil
}

// compileWith compiles the automation's source against root.
func (s *Service) compileWith(
	ctx context.Context,
	root *symbol.Symbol,
	automation AutomationArc,
) (arc.Program, error) {
	return s.cfg.Compile(ctx, automation, root)
}

func compileSource(
	ctx context.Context,
	automation AutomationArc,
	root *symbol.Symbol,
) (arc.Program, error) {
	switch src := automation.Source.Variant.(type) {
	case TextSource:
		return arc.CompileText(ctx, src.Text.Materialize(), root)
	case GraphSource:
		return arc.CompileGraph(ctx, src.Graph, root)
	}
	return arc.Program{}, errors.Newf("automation %s has no source", automation.Key)
}

// hashModules returns the text hash of the module that a program of the project reader
// sees at each path. A path at which it sees no module is left out.
func (s *Service) hashModules(
	ctx context.Context,
	snap gorp.Snapshot,
	reader *project.Key,
	paths []string,
) (map[string]string, error) {
	hashes := make(map[string]string, len(paths))
	for _, path := range paths {
		a, err := s.retrieveArc(ctx, snap, reader, path)
		if errors.Is(err, symbol.ErrModuleNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if a.Type() != TypeModule {
			continue
		}
		if hashes[path], err = Hash(a.Base()); err != nil {
			return nil, err
		}
	}
	return hashes, nil
}

// analyzeModule checks the module's source under the module rules against root and
// returns its analysis. A module links no code of its own, so analysis is its whole
// compile.
func (s *Service) analyzeModule(
	ctx context.Context,
	root *symbol.Symbol,
	module ModuleArc,
) (ir.IR, error) {
	src, ok := module.Source.Variant.(TextSource)
	if !ok {
		return ir.IR{}, errors.New("a module must be written as text")
	}
	parsed, diag := arctext.Parse(src.Text.Materialize())
	if diag != nil && !diag.Ok() {
		return ir.IR{}, diag
	}
	analysis, diag := arctext.AnalyzeModule(ctx, parsed, root)
	if diag != nil && !diag.Ok() {
		return ir.IR{}, diag
	}
	return analysis, nil
}

// OpenService instantiates a new Arc service using the provided configurations. Each
// configuration will be used as an override for the previous configuration in the list.
// See ServiceConfig for the fields to set.
func OpenService(
	ctx context.Context,
	configs ...ServiceConfig,
) (s *Service, err error) {
	cfg, err := config.New(ServiceConfig{
		TextSweepQuiescence: 5 * telem.Second,
		TextSweepThreshold:  128,
		TaskSyncDebounce:    500 * telem.Millisecond,
		LocalChannelLimit:   symbol.DefaultLocalChannelLimit,
		Now:                 telem.Now,
		Compile:             compileSource,
	}, configs...)
	if err != nil {
		return nil, err
	}
	s = newService(cfg)
	cleanup, ok := service.NewOpener(ctx, &s.closer)
	defer func() { err = cleanup(err) }()
	if err = s.openSyncs(); !ok(err, nil) {
		return nil, err
	}
	ok(nil, xio.NoFailCloserFunc(cfg.DB.Observe().OnChange(s.followCommit)))
	if err = s.registerImEx(ok); !ok(err, nil) {
		return nil, err
	}
	if cfg.Signals != nil {
		if err = s.publishSignals(ctx, ok); !ok(err, nil) {
			return nil, err
		}
	}
	return s, nil
}

func newService(cfg ServiceConfig) *Service {
	return &Service{
		cfg:           cfg,
		reserved:      reservedNames(),
		state:         cfg.Table.state,
		table:         cfg.Table.table,
		indexes:       cfg.Table.indexes,
		channelRefs:   cfg.Table.channelRefs,
		folders:       cfg.Table.folders,
		root:          cfg.Table.root,
		drifts:        cfg.Table.drifts,
		params:        cfg.Table.params,
		resyncs:       cfg.Table.resyncs,
		deletes:       gorp.NewAttachment[Key](),
		editedModules: newUnsynced(),
		pathChanges:   gorp.NewAttachment[struct{}](),
		sweeper: newTextSweeper(
			cfg.Now,
			cfg.TextSweepQuiescence,
			cfg.TextSweepThreshold,
		),
		written:     stamp.New[Key](),
		folderState: actions.NewState[folder.Key, folder.Action](cfg.DB),
	}
}

// opener adds a resource to the service closer. It returns false when opening must
// stop.
type opener = func(err error, c io.Closer) bool

// openSyncs creates the debouncers that resync Arcs. Run runs them.
func (s *Service) openSyncs() (err error) {
	if s.taskSync, err = debounce.NewKeyed(
		syncConfig(s.cfg.TaskSyncDebounce, s.resync),
	); err != nil {
		return err
	}
	if s.importerSync, err = debounce.NewKeyed(
		syncConfig(s.cfg.TaskSyncDebounce, s.resyncImporters),
	); err != nil {
		return err
	}
	s.pathSync, err = debounce.NewKeyed(
		syncConfig(s.cfg.TaskSyncDebounce, s.resyncImporting),
	)
	return err
}

// trigger schedules key on k. A trigger after Run returns is dropped with the rest of
// the work of Run.
func trigger[K comparable](l *alamos.Logger, k *debounce.Keyed[K], key K) {
	if err := errors.Skip(k.Trigger(key), debounce.ErrStopped); err != nil {
		l.Error("failed to schedule arc resync", zap.Error(err))
	}
}

func syncConfig[K comparable](
	delay telem.TimeSpan,
	callback func(context.Context, K),
) debounce.KeyedConfig[K] {
	return debounce.KeyedConfig[K]{
		Delay:    delay.Duration(),
		MaxDelay: delay.Duration() * 4,
		Callback: callback,
	}
}

func (s *Service) registerImEx(ok opener) error {
	if err := s.cfg.ImEx.RegisterImportExporter(s); !ok(err, nil) {
		return err
	}
	for _, t := range []Type{TypeAutomation, TypeModule} {
		if err := s.cfg.ImEx.RegisterImporter(versions.FileType(t), s); !ok(err, nil) {
			return err
		}
	}
	return nil
}

// publishSignals publishes the Arc and folder changes as signals. Like openSyncs, it
// returns nil when ok rejects a step only because the open context ended.
func (s *Service) publishSignals(ctx context.Context, ok opener) error {
	if err := s.cfg.Signals.PublishActions(ctx, signals.ActionConfig[Key, Action]{
		Name:     "sy_arc_set",
		Actions:  s.state,
		Resource: ResourceID,
		Table:    tableName,
	}); !ok(err, nil) {
		return err
	}
	if err := s.cfg.Signals.PublishTable(ctx, signals.TableConfig[Key, *Arc]{
		Changes:     s.table.Changes,
		Resource:    ResourceID,
		SetDisabled: new(true),
	}); !ok(err, nil) {
		return err
	}
	if err := s.cfg.Signals.PublishTable(
		ctx,
		signals.TableConfig[folder.Key, *folder.Folder]{
			Changes:    s.folders.Changes,
			Resource:   folder.ResourceID,
			SetName:    folder.SetChannelName,
			DeleteName: folder.DeleteChannelName,
		},
	); !ok(err, nil) {
		return err
	}
	return s.cfg.Signals.PublishActions(
		ctx,
		signals.ActionConfig[folder.Key, folder.Action]{
			Name:     folder.ActionChannelName,
			Actions:  s.folderState,
			Resource: folder.ResourceID,
		},
	)
}

// OnAction calls handler with each action batch that a transaction attaches, after the
// transaction commits. handler runs as a reader of gorp.DB.Observe does, so it must not
// commit on its own goroutine. The returned Disconnect removes the handler.
func (s *Service) OnAction(
	handler func(context.Context, actions.Scoped[Key, Action]),
) observe.Disconnect {
	return s.state.OnChange(handler)
}

// NewWriter opens a new writer for creating, updating, and deleting Arcs in tx.
func (s *Service) NewWriter(tx gorp.Tx) Writer {
	return Writer{
		tx:               tx,
		root:             s.root,
		folders:          s.folders,
		reserved:         s.reserved,
		channels:         s.cfg.Channel,
		tasks:            s.cfg.Task,
		matchTasks:       s.cfg.MatchTasks,
		status:           s.cfg.Status,
		table:            s.table,
		drifts:           s.drifts,
		dispatcher:       s.state.Dispatcher(),
		folderDispatcher: s.folderState.Dispatcher(),
		sweeper:          s.sweeper,
		written:          s.written,
		held:             heldChannels{params: s.params},
		resyncs:          s.resyncs,
		deletes:          s.deletes,
		editedModules:    s.editedModules,
		pathChanges:      s.pathChanges,
		rebuild:          s.buildIn,
		hashModules:      s.hashModules,
		now:              s.cfg.Now,
	}
}

// TaskKeys returns the keys of the tasks of the Arcs with the given keys, read through
// snap. Writer.Delete deletes the same tasks.
func (s *Service) TaskKeys(
	ctx context.Context,
	snap gorp.Snapshot,
	keys ...Key,
) ([]task.Key, error) {
	return retrieveTaskKeys(ctx, s.cfg.Task, snap, s.cfg.MatchTasks(keys...))
}

// PlanDelete returns what a delete of the Arcs with keys would do to the records that
// hold them, as gorp.Table.PlanDelete does. A task that runs one of the Arcs is in
// Restricts, and Writer.Delete deletes it. PlanDelete reads snap and writes nothing.
func (s *Service) PlanDelete(
	ctx context.Context,
	snap gorp.Snapshot,
	keys []Key,
) (gorp.DeleteEffects, error) {
	return s.table.PlanDelete(ctx, snap, keys)
}

// AutoStarts returns the name of each task in snap that runs the Arc with key and
// starts when its Driver starts.
func (s *Service) AutoStarts(
	ctx context.Context,
	snap gorp.Snapshot,
	key Key,
) ([]string, error) {
	var tasks []task.Task
	if err := s.cfg.Task.NewRetrieve().
		Where(s.cfg.MatchTasks(key)).
		Entries(&tasks).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	var names []string
	for _, t := range tasks {
		var cfg taskversions.Config
		if err := t.Config.Unmarshal(&cfg); err != nil {
			return nil, err
		}
		if cfg.AutoStart {
			names = append(names, t.Name)
		}
	}
	return names, nil
}

// Idempotency returns the idempotency index of Arcs.
func (s *Service) Idempotency() gorp.IdempotencyIndex[Key] { return s.table.Idempotency() }

// NewRetrieve opens a new query builder for retrieving Arcs from Synnax.
func (s *Service) NewRetrieve() Retrieve {
	return Retrieve{
		gorp:    s.table.NewRetrieve(),
		indexes: s.indexes,
	}
}
