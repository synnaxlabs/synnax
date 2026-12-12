// Copyright 2026 Synnax Labs, Inc.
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
	"slices"
	"sync"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/lsp"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/symbol"
	arctext "github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/arc/directory"
	"github.com/synnaxlabs/synnax/pkg/service/arc/drift"
	"github.com/synnaxlabs/synnax/pkg/service/arc/program"
	"github.com/synnaxlabs/synnax/pkg/service/arc/ranges"
	arcstatus "github.com/synnaxlabs/synnax/pkg/service/arc/status"
	"github.com/synnaxlabs/synnax/pkg/service/arc/versions"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/debounce"
	"github.com/synnaxlabs/x/errors"
	xio "github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/service"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/stamp"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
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
	// Signals is used to broadcast collaborative-edit actions to the cluster.
	//
	// [OPTIONAL] - Defaults to nil.
	Signals *signals.Provider
	// ImEx is the import/export registry the Arc service registers itself with as the
	// exporter for Arc resources during OpenService.
	//
	// [REQUIRED]
	ImEx *imex.Service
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
		opts ...arc.Option,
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
	c.Signals = override.Nil(c.Signals, other.Signals)
	c.ImEx = override.Nil(c.ImEx, other.ImEx)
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
	v := validate.New("arc")
	v.NotNil("db", c.DB)
	v.NotNil("table", c.Table)
	v.NotNil("channel", c.Channel)
	v.NotNil("group", c.Group)
	v.NotNil("task", c.Task)
	v.NotNil("match_tasks", c.MatchTasks)
	v.NotNil("status", c.Status)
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
	table   *gorp.Table[Key, Arc]
	indexes indexes
	// drifts stores what changed in each deployed automation since its deploy.
	drifts *gorp.Table[drift.Key, drift.Record]
	// params returns the channel params of each standard flow function.
	params func() channelParams
	closer xio.MultiCloser
	cfg    ServiceConfig
	// directories stores the directories below root.
	directories *directory.Table
	// root is the directory that holds every Arc.
	root directory.Key
	// reserved holds the standard module names, which no entry of root may take.
	reserved set.Set[string]
	state    *actions.State[Key, Action]
	sweeper  textSweeper
	written  *stamp.Set[Key]
	taskSync *debounce.Keyed[syncKey]
	// resyncs and deletes hold the Arcs that a transaction changed and deleted.
	// followCommit reads them once the transaction commits.
	resyncs *gorp.Attachment[Key]
	deletes *gorp.Attachment[Key]
	// editedModules holds the modules whose text a transaction changed. followCommit
	// resyncs their importers.
	editedModules *gorp.Attachment[Key]
	// importerSync schedules a resync of every importer of an edited module.
	importerSync *debounce.Keyed[Key]
	// pathChanges marks each transaction that may change which module an import path
	// names. followCommit then triggers pathSync to resync each Arc with an import.
	pathChanges *gorp.Attachment[struct{}]
	pathSync    *debounce.Keyed[struct{}]
	// directoryState holds the actions that change directories.
	directoryState *actions.State[directory.Key, directory.Action]
}

// checkedRoot builds the production analysis root: the STL, status, and ranges modules,
// the Core channel resolver, and the user modules below Arcs. The root looks up
// channels and modules in snap and records each lookup in lookups. A root resolves each
// channel name and module the same way for its lifetime, so build one per compile. The
// returned guard reads a bare name for the kept channels with keys, the lists of the
// Arc that the root compiles (resolver.BareGuard).
func (s *Service) checkedRoot(
	ctx context.Context,
	snap gorp.Snapshot,
	lookups *resolver.Lookups,
	keys []channel.Key,
) (*symbol.Symbol, *resolver.BareGuard, error) {
	channels := resolver.NewChecked(s.cfg.Channel, snap, lookups)
	guard, err := resolver.NewBareGuard(
		ctx,
		s.cfg.Channel,
		snap,
		lookups,
		channels,
		keys,
		nil,
	)
	if err != nil {
		return nil, nil, err
	}
	root := s.newRoot(guard, channels, s.checkedModuleSource(snap, lookups), nil, true)
	guard.Bind(root)
	return root, guard, nil
}

// newRoot builds a root that resolves its channel names with channels and the channel
// names of each module it imports with modules. With hidden, its diagnostics name no
// channel that its text does not, for a root whose channels are not only those that the
// reader of the diagnostics may see.
func (s *Service) newRoot(
	channels, modules symbol.Resolver,
	source func(context.Context, string) (arctext.Text, error),
	paths func(context.Context) ([]string, error),
	hidden bool,
) *symbol.Symbol {
	cfg := parser.Config{AllowDashedNames: s.allowDashedNames()}
	loader := arctext.NewLoader(arctext.LoaderConfig{
		Source:             source,
		Paths:              paths,
		Channels:           modules,
		Ambient:            standardSymbols,
		Config:             cfg,
		ChannelNamesHidden: hidden,
	})
	return symbol.NewRoot(
		channels,
		standardSymbols(),
		symbol.WithModules(loader),
		symbol.WithParserConfig(cfg),
		symbol.WithLocalChannelLimit(s.cfg.LocalChannelLimit),
		symbol.WithChannelNamesHidden(hidden),
	)
}

func standardSymbols() []*symbol.Symbol {
	return slices.Concat(
		stl.NewSymbols(),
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
	v := validate.New("arc.lsp")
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
		Instrumentation:  s.cfg.Child("lsp"),
		NewRoot:          func() *symbol.Symbol { return s.newLSPRoot(cfg.Allowed) },
		AllowDashedNames: s.allowDashedNames(),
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
			observe.Translator[gorp.TxReader[channel.Key, channel.Channel], struct{}]{
				Observable: s.cfg.Channel.Observe(),
				Translate: func(
					context.Context,
					gorp.TxReader[channel.Key, channel.Channel],
				) (struct{}, bool) {
					return struct{}{}, true
				},
			},
			observe.Translator[gorp.TxReader[Key, Arc], struct{}]{
				Observable: s.table.Observe(),
				Translate:  moduleChanged,
			},
			observe.Translator[gorp.TxReader[directory.Key, directory.Directory], struct{}]{
				Observable: s.directories.Observe(),
				Translate: func(
					context.Context,
					gorp.TxReader[directory.Key, directory.Directory],
				) (struct{}, bool) {
					return struct{}{}, true
				},
			},
			observe.Translator[gorp.Commit, struct{}]{
				Observable: s.cfg.DB.Observe(),
				Translate:  s.channelFolderUpdated,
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
func moduleChanged(_ context.Context, r gorp.TxReader[Key, Arc]) (struct{}, bool) {
	for c := range r {
		if c.Kind == gorp.ChangeDelete || c.Value.Type() == TypeModule {
			return struct{}{}, true
		}
	}
	return struct{}{}, false
}

// newLSPRoot builds a root that reads the DB with no snapshot, since the LSP analyzes
// outside any scope the Core holds. It hides the records that allowed rejects.
func (s *Service) newLSPRoot(
	allowed func(context.Context) (func(resource.ID) bool, error),
) *symbol.Symbol {
	access := &readAccess{read: allowed}
	readable := Match(func(ctx gorp.Context, _ Retrieve, a *Arc) (bool, error) {
		return access.allows(ctx, a.ResourceID())
	})
	channels := resolver.NewConsistent(
		resolver.NewSubject(s.cfg.Channel, s.cfg.DB, access.predicate),
	)
	return s.newRoot(
		channels,
		channels,
		s.moduleSource(s.cfg.DB, readable),
		s.modulePaths(access.allows),
		false,
	)
}

// readAccess reads the access of an LSP subject at the first lookup of one root.
type readAccess struct {
	read    func(context.Context) (func(resource.ID) bool, error)
	once    sync.Once
	allowed func(resource.ID) bool
	err     error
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

func (s *Service) Close() error { return s.closer.Close() }

// NewDirectoryRetrieve opens a query for Arc directories.
func (s *Service) NewDirectoryRetrieve() directory.Retrieve {
	return s.directories.NewRetrieve()
}

// allowDashedNames reports whether Arc may treat '-' as an identifier character, which
// is permitted exactly when channel-name validation is disabled.
func (s *Service) allowDashedNames() bool {
	return resolver.AllowDashedNames(s.cfg.Channel)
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
		return AutomationArc{}, errors.Wrapf(
			validate.ErrValidation,
			"modules cannot be deployed independently. Import %q from an "+
				"automation instead",
			b.entry.Base().Name,
		)
	}
	if b.err != nil {
		return AutomationArc{}, b.err
	}
	automation.Program = &b.program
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
	if len(tasks) == 0 || tasks[0].Rack != driver {
		return nil
	}
	var a Arc
	if err := s.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, Arc](key)).
		Entry(&a).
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
	return resolver.CompileConsistent(ctx, s.cfg.DB, func(
		snap gorp.Snapshot,
		lookups *resolver.Lookups,
	) (Build, error) {
		b, err := s.buildIn(ctx, snap, lookups, key)
		if err != nil || b.err == nil {
			return b, err
		}
		return b, s.buildFailed(ctx, snap, &b)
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
	a, hash, err := s.retrieveHashed(ctx, snap, key)
	if err != nil {
		return Build{}, err
	}
	base := a.Base()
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
			slices.Equal(next.Writes, base.Writes), nil
	})
	b := Build{lookups: lookups, entry: a}
	root, guard, err := s.checkedRoot(
		ctx,
		snap,
		lookups,
		slices.Concat(base.Reads, base.Writes),
	)
	if err != nil {
		return Build{}, err
	}
	switch v := a.Variant.(type) {
	case AutomationArc:
		var program arc.Program
		program, b.err = s.compileWith(ctx, root, v)
		b.loaded = arctext.LoadedPaths(root)
		b.failed = arctext.FailedPaths(root)
		_, graph := v.Source.Variant.(GraphSource)
		held := programChannels(program.IR, graph)
		if b.err == nil && graph {
			b.err = guard.CheckChannels(ctx, held)
		} else if b.err == nil {
			b.err = guard.Check(ctx)
		}
		if b.err == nil {
			if err = s.buildModules(ctx, snap, &b); err != nil {
				return Build{}, err
			}
		}
		if b.err == nil {
			b.program = program
			b.reads, b.writes = channelKeys(held)
		}
	case ModuleArc:
		var analysis ir.IR
		analysis, b.err = s.analyzeModule(ctx, root, v)
		b.failed = arctext.FailedPaths(root)
		if b.err == nil {
			if b.err = guard.Check(ctx); b.err == nil {
				b.reads, b.writes = channelKeys(programChannels(analysis, false))
			}
		}
	}
	return b, nil
}

// buildModules builds each module that the compile of b loaded, as buildIn does, since
// the compile reads a module through the loader with no guard of the lists of the
// module. b.err becomes the failure of the first module that does not build, named by
// its path. buildModules reads through snap and records each lookup in b.
func (s *Service) buildModules(
	ctx context.Context,
	snap gorp.Snapshot,
	b *Build,
) error {
	moduleKey := s.checkedModuleKey(snap, b.lookups)
	for _, path := range b.loaded {
		key, err := moduleKey(ctx, path)
		if err != nil {
			return err
		}
		m, err := s.buildIn(ctx, snap, b.lookups, key)
		if err != nil {
			return err
		}
		if m.err != nil {
			b.err = errors.Wrapf(m.err, "module %q", path)
			break
		}
	}
	return nil
}

// buildFailed builds alone each module that the compile of b failed to load, as buildIn
// does. The compile reads a module through the loader with no guard of the lists of the
// module, so a module whose bare name reads a kept channel in a folder fails there as
// an unknown name. Alone, the guard of its lists refuses the bare name. b.err joins the
// failure of each module that does not build alone, named by its path, before its own.
// A path that holds no module is left out. buildFailed reads through snap and records
// each lookup in b.
func (s *Service) buildFailed(ctx context.Context, snap gorp.Snapshot, b *Build) error {
	moduleKey := s.checkedModuleKey(snap, b.lookups)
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

// checkedModuleKey returns a read of the key of the module at an import path through
// snap, or the zero Key when the path holds no module. It records each read in lookups.
func (s *Service) checkedModuleKey(
	snap gorp.Snapshot,
	lookups *resolver.Lookups,
) func(context.Context, string) (Key, error) {
	return resolver.CheckedRead(
		snap,
		lookups,
		func(ctx context.Context, snap gorp.Snapshot, path string) (Key, error) {
			a, err := s.retrieveArc(ctx, snap, path)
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

// programChannels returns the channels of each node, function, and declared stage and
// sequence of program. For a graph, only its functions and declarations count: the node
// configs reference their own channels.
func programChannels(program ir.IR, graph bool) []types.Channels {
	// A body that no line uses has no node, so its symbol holds its channels.
	var bodies []*symbol.Symbol
	if program.Symbols != nil {
		bodies = lo.Filter(
			program.Symbols.Children(),
			func(s *symbol.Symbol, _ int) bool { return s.IsTemplate() },
		)
	}
	held := make(
		[]types.Channels,
		0,
		len(program.Nodes)+len(program.Functions)+len(bodies),
	)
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
	if err := s.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, Arc](key)).
		Entry(&a).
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
	return s.cfg.Compile(
		ctx, automation, root, arc.WithAllowDashedNames(s.allowDashedNames()),
	)
}

func compileSource(
	ctx context.Context,
	automation AutomationArc,
	root *symbol.Symbol,
	opts ...arc.Option,
) (arc.Program, error) {
	switch src := automation.Source.Variant.(type) {
	case TextSource:
		return arc.CompileText(ctx, src.Text.Materialize(), root, opts...)
	case GraphSource:
		return arc.CompileGraph(ctx, src.Graph, root, opts...)
	}
	return arc.Program{}, errors.Newf("automation %s has no source", automation.Key)
}

// hashModules returns the text hash of the module at each path. A path that holds no
// module is left out.
func (s *Service) hashModules(
	ctx context.Context,
	snap gorp.Snapshot,
	paths []string,
) (map[string]string, error) {
	hashes := make(map[string]string, len(paths))
	for _, path := range paths {
		a, err := s.retrieveArc(ctx, snap, path)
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
	cfg := parser.Config{AllowDashedNames: s.allowDashedNames()}
	parsed, diag := arctext.Parse(src.Text.Materialize(), cfg)
	if diag != nil && !diag.Ok() {
		return ir.IR{}, diag
	}
	analysis, diag := arctext.AnalyzeModule(ctx, parsed, root, cfg)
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
	// ctx can end before the service closes.
	if err = s.openSyncs(context.WithoutCancel(ctx), ok); !ok(err, nil) {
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
		directories:   cfg.Table.directories,
		root:          cfg.Table.root,
		drifts:        cfg.Table.drifts,
		params:        cfg.Table.params,
		resyncs:       cfg.Table.resyncs,
		deletes:       gorp.NewAttachment[Key](),
		editedModules: gorp.NewAttachment[Key](),
		pathChanges:   gorp.NewAttachment[struct{}](),
		sweeper: newTextSweeper(
			cfg.Now,
			cfg.TextSweepQuiescence,
			cfg.TextSweepThreshold,
		),
		written:        stamp.New[Key](),
		directoryState: actions.NewState[directory.Key, directory.Action](cfg.DB),
	}
}

// opener adds a resource to the service closer. It returns false when opening must
// stop.
type opener = func(err error, c io.Closer) bool

// openSyncs opens the debouncers that resync Arcs. It returns nil when ok rejects a
// resource only because the open context ended, so the caller must check ok again.
func (s *Service) openSyncs(ctx context.Context, ok opener) (err error) {
	if s.taskSync, err = debounce.NewKeyed(
		ctx,
		syncConfig(s.cfg.TaskSyncDebounce, s.resync),
	); !ok(err, s.taskSync) {
		return err
	}
	if s.importerSync, err = debounce.NewKeyed(
		ctx,
		syncConfig(s.cfg.TaskSyncDebounce, s.resyncImporters),
	); !ok(err, s.importerSync) {
		return err
	}
	s.pathSync, err = debounce.NewKeyed(
		ctx,
		syncConfig(s.cfg.TaskSyncDebounce, s.resyncImporting),
	)
	ok(err, s.pathSync)
	return err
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

// publishSignals publishes the Arc and directory changes as signals. Like openSyncs, it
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
	if err := s.cfg.Signals.PublishTable(ctx, signals.TableConfig[Key, Arc]{
		Changes:     s.table.Changes,
		Resource:    ResourceID,
		SetDisabled: new(true),
	}); !ok(err, nil) {
		return err
	}
	if err := s.cfg.Signals.PublishTable(
		ctx,
		signals.TableConfig[directory.Key, directory.Directory]{
			Changes:    s.directories.Changes,
			Resource:   directory.ResourceID,
			SetName:    directory.SetChannelName,
			DeleteName: directory.DeleteChannelName,
		},
	); !ok(err, nil) {
		return err
	}
	return s.cfg.Signals.PublishActions(
		ctx,
		signals.ActionConfig[directory.Key, directory.Action]{
			Name:     "sy_arc_directory_action_set",
			Actions:  s.directoryState,
			Resource: directory.ResourceID,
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

// OnDirectoryAction calls handler with each directory action batch that a transaction
// attaches, after the transaction commits. It has the contract of OnAction.
func (s *Service) OnDirectoryAction(
	handler func(context.Context, actions.Scoped[directory.Key, directory.Action]),
) observe.Disconnect {
	return s.directoryState.OnChange(handler)
}

// NewWriter opens a new writer for creating, updating, and deleting Arcs in tx.
func (s *Service) NewWriter(tx gorp.Tx) Writer {
	return Writer{
		tx:                  tx,
		root:                s.root,
		directories:         s.directories,
		reserved:            s.reserved,
		tasks:               s.cfg.Task,
		matchTasks:          s.cfg.MatchTasks,
		status:              s.cfg.Status,
		table:               s.table,
		drifts:              s.drifts,
		dispatcher:          s.state.Dispatcher(),
		directoryDispatcher: s.directoryState.Dispatcher(),
		sweeper:             s.sweeper,
		written:             s.written,
		resyncs:             s.resyncs,
		deletes:             s.deletes,
		editedModules:       s.editedModules,
		pathChanges:         s.pathChanges,
		rebuild:             s.buildIn,
		hashModules:         s.hashModules,
		now:                 s.cfg.Now,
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

// Idempotency returns the idempotency index of Arcs.
func (s *Service) Idempotency() gorp.IdempotencyIndex[Key] { return s.table.Idempotency() }

// NewRetrieve opens a new query builder for retrieving Arcs from Synnax.
func (s *Service) NewRetrieve() Retrieve {
	return Retrieve{
		gorp:    s.table.NewRetrieve(),
		indexes: s.indexes,
	}
}
