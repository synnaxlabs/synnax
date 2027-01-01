// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package task stores the tasks that racks run, such as hardware reads, writes, and
// scans. Clients send commands to tasks and read their statuses through it.
package task

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"uuid"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/synnax/pkg/service/task/versions"
	xconfig "github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	xio "github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/service"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// ServiceConfig is the configuration for creating a Service.
type ServiceConfig struct {
	// DB is the Gorp database that tasks will be stored in.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Rack manages the racks that tasks run on.
	//
	// [REQUIRED]
	Rack *rack.Service
	// Status defines and processes task statuses.
	//
	// [REQUIRED]
	Status *status.Service
	// Channel creates the channels that tasks use, and gives the data types that the
	// config hash of a task covers. With none, the hash covers no data types.
	//
	// [OPTIONAL]
	Channel *channel.Service
	// Signals propagates task changes through Synnax signal channels.
	//
	// [OPTIONAL]
	Signals *signals.Provider
	// ImEx is the import/export registry the task service registers itself with as the
	// exporter for task resources during OpenService.
	//
	// [REQUIRED]
	ImEx *imex.Service
	// Configs routes task types to the store that owns their configuration records.
	//
	// [REQUIRED]
	Configs config.Registry
	// ImExExcluded lists the task types with no file form. Export refuses them and no
	// importer is registered for them.
	//
	// [OPTIONAL]
	ImExExcluded []string
	// MatchArcs returns a filter for the tasks that run any of the Arcs with the given
	// keys.
	//
	// [OPTIONAL] - A retrieve that filters by Arc fails without it.
	MatchArcs func(arcs ...uuid.UUID) Filter
	// ICDUses returns the ID of every record in snap that uses the ICD with key.
	//
	// [OPTIONAL] - A retrieve that filters by ICD fails without it.
	ICDUses func(
		ctx context.Context,
		snap gorp.Snapshot,
		key uuid.UUID,
	) ([]resource.ID, error)
	// Holders names the tables whose records stand for a task.
	//
	// [OPTIONAL] - A retrieve that filters by ICD or by device fails without it.
	Holders *config.Holders
	// RackOf returns the rack that a record a config uses sits on, and false when it
	// sits on none. A task whose config uses records on a rack goes on that rack.
	//
	// [OPTIONAL] - nil leaves every task on the rack that its writer gives it.
	RackOf func(
		ctx context.Context,
		tx gorp.Tx,
		target gorp.Target,
	) (rack.Key, bool, error)
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL] - Defaults to noop instrumentation.
	alamos.Instrumentation
}

var _ xconfig.Config[ServiceConfig] = ServiceConfig{}

// Override implements xconfig.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.DB = override.Nil(c.DB, other.DB)
	c.Rack = override.Nil(c.Rack, other.Rack)
	c.Status = override.Nil(c.Status, other.Status)
	c.Channel = override.Nil(c.Channel, other.Channel)
	c.Signals = override.Nil(c.Signals, other.Signals)
	c.ImEx = override.Nil(c.ImEx, other.ImEx)
	c.Configs = override.Zero(c.Configs, other.Configs)
	c.ImExExcluded = override.Slice(c.ImExExcluded, other.ImExExcluded)
	c.MatchArcs = override.Nil(c.MatchArcs, other.MatchArcs)
	c.ICDUses = override.Nil(c.ICDUses, other.ICDUses)
	c.Holders = override.Nil(c.Holders, other.Holders)
	c.RackOf = override.Nil(c.RackOf, other.RackOf)
	return c
}

// Validate implements xconfig.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("rack", c.Rack)
	v.NotNil("status", c.Status)
	v.NotNil("imex", c.ImEx)
	v.Ternary("configs", c.Configs.IsZero(), "must be non-zero")
	return v.Error()
}

type Service struct {
	cfg               ServiceConfig
	closer            xio.MultiCloser
	table             *gorp.Table[Key, *Task]
	indexes           indexes
	state             *actions.State[Key, Action]
	commandChannelKey channel.Key
}

// Observe returns an observable that notifies callers of changes to task entries.
func (s *Service) Observe() observe.Observable[gorp.TxReader[Key, *Task]] {
	return s.table.Observe()
}

func OpenService(
	ctx context.Context,
	configs ...ServiceConfig,
) (s *Service, err error) {
	cfg, err := xconfig.New(ServiceConfig{}, configs...)
	if err != nil {
		return nil, err
	}
	s = &Service{
		cfg:     cfg,
		indexes: newIndexes(),
		state:   actions.NewState[Key, Action](cfg.DB),
	}
	cleanup, ok := service.NewOpener(ctx, &s.closer)
	defer func() { err = cleanup(err) }()
	if s.table, err = gorp.OpenTable(ctx, gorp.TableConfig[Key, *Task]{
		DB:         cfg.DB,
		Name:       tableName,
		Indexes:    s.indexes.all(),
		References: s.indexes.references(),
		Migrations: versions.NewMigrations(versions.MigrationsConfig{
			Status:  cfg.Status,
			Configs: cfg.Configs,
		}),
		OnRewrite:       s.sendRewrite,
		Instrumentation: cfg.Instrumentation,
	}); !ok(err, s.table) {
		return nil, err
	}
	if err = s.registerImEx(); !ok(err, nil) {
		return nil, err
	}
	if cfg.Channel != nil {
		if s.commandChannelKey, err = s.createCommandChannel(ctx); !ok(err, nil) {
			return nil, err
		}
	}
	disconnect := cfg.Rack.OnSuspect(s.onSuspectRack)
	ok(nil, xio.NoFailCloserFunc(disconnect))
	// A detach or retarget changes a config, and a write to a record that a config
	// hashes can change its hash, so the task stores the new hash in the same
	// transaction. The write never fails because the config no longer fits the record:
	// the task status reports it.
	for _, t := range cfg.Configs.Types() {
		store, _ := cfg.Configs.Store(t)
		store.SetHooks(config.Hooks{
			OnRewrite: func(ctx context.Context, tx gorp.Tx, key uuid.UUID) error {
				return s.NewWriter(tx).syncConfig(ctx, key)
			},
			OnTargetSet: func(ctx context.Context, tx gorp.Tx, key uuid.UUID) error {
				// SyncConfigs does this for every task after the migrations, and says
				// on a status what it removed.
				if gorp.IsMigrating(tx) {
					return nil
				}
				return gorp.Derive(tx, func() error {
					_, err := s.NewWriter(tx).targetSet(ctx, key)
					return err
				})
			},
		})
	}
	if cfg.Signals != nil {
		if err = s.publishSignals(ctx); !ok(err, nil) {
			return nil, err
		}
	}
	return s, nil
}

// sendRewrite attaches to tx the fields of t that the delete of a folder or a channel
// can change, because that delete rewrites t outside any task write.
func (s *Service) sendRewrite(_ context.Context, tx gorp.Tx, t *Task) error {
	folder := NewRemoveAction(RemovePayload{Key: "channel_group"})
	if t.ChannelGroup != nil {
		folder = NewSetAction(SetPayload{
			Path:  []string{"channel_group"},
			Value: *t.ChannelGroup,
		})
	}
	s.state.Dispatcher().Attach(tx, t.Key, folder, NewSetAction(
		SetPayload{Path: []string{"tares"}, Value: t.Tares},
	))
	return nil
}

// SyncConfigs brings the config of each task in step with the records that it
// references, as a write of those records does: it removes each part that references a
// part that a record no longer holds, stores the config hash, and reports on the task
// whether the config fits. For each task whose config lost a part, it also writes a
// warning status that names the task. Call it after every migration that can change a
// config or a record that it references, and before the Driver configures the tasks.
func (s *Service) SyncConfigs(ctx context.Context) error {
	return s.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		var tasks []Task
		if err := s.NewRetrieve().Entries(&tasks).Exec(ctx, tx); err != nil {
			return err
		}
		names := make(map[string]int, len(tasks))
		for _, t := range tasks {
			names[t.Name]++
		}
		w := s.NewWriter(tx)
		for _, t := range tasks {
			detached, err := w.targetSet(ctx, t.Key)
			if err != nil {
				return err
			}
			if !detached {
				continue
			}
			s.cfg.L.Info(
				"removed task config parts that reference deleted parts of records",
				zap.Stringer("task", t.Key),
				zap.String("type", t.Type),
			)
			report := detachedStatus(t, names[t.Name] > 1)
			if err := w.status.Set(ctx, &report); err != nil {
				return err
			}
		}
		return nil
	})
}

// detachedStatus returns the warning status that names t after SyncConfigs removed
// parts of its config. No resource owns it: the status of t holds its run state.
// shared is whether another task has the name of t, as the status cannot link to t.
func detachedStatus(t Task, shared bool) status.Status[any] {
	description := "The ICD of this task no longer holds some fields that the task " +
		"used, so the upgrade removed them from the task. Open the task, and add a " +
		"field for each channel that still needs data."
	if shared {
		description += fmt.Sprintf(
			" Another task is also named %q, so check each task with this name.",
			t.Name,
		)
	}
	return status.Status[any]{
		Name:        t.Name,
		Variant:     status.VariantWarning,
		Message:     "Removed deleted fields from the task",
		Description: description,
		Time:        telem.Now(),
	}
}

// DisableAutoStarts makes every task wait for a person to start it, and writes one
// warning status that names the tasks that did not wait before. It is for a Core that
// was rebuilt from a backup, whose lost Core can still run. Call it after
// SyncConfigs and before the Driver configures the tasks, so that none of them starts.
// A config that a newer rule refuses does not stop it.
func (s *Service) DisableAutoStarts(ctx context.Context, tx gorp.Tx) error {
	var tasks []Task
	if err := s.NewRetrieve().Entries(&tasks).Exec(ctx, tx); err != nil {
		return err
	}
	w := s.NewWriter(tx)
	var names []string
	for _, t := range tasks {
		_, store, err := w.withStore(ctx, t.Key)
		if err != nil {
			return err
		}
		disabled, err := store.DisableAutoStart(ctx, tx, t.Key)
		if err != nil {
			return err
		}
		if !disabled {
			continue
		}
		if err = w.syncConfig(ctx, t.Key); err != nil {
			return err
		}
		names = append(names, t.Name)
	}
	if len(names) == 0 {
		return nil
	}
	slices.Sort(names)
	s.cfg.L.Warn(
		"turned off the auto start of tasks, because this Core was rebuilt from a "+
			"backup",
		zap.Strings("tasks", names),
	)
	report := rebuiltStatus(names)
	return w.status.Set(ctx, &report)
}

// autoStartStatusKey is the key of the status of DisableAutoStarts. The status of a
// later restore replaces the one that its backup holds.
const autoStartStatusKey = "task_auto_start"

// rebuiltStatus returns the warning status that lists names, the tasks that
// DisableAutoStarts changed.
func rebuiltStatus(names []string) status.Status[any] {
	return status.Status[any]{
		Key:     autoStartStatusKey,
		Variant: status.VariantWarning,
		Message: "Auto start is off after the restore",
		Description: "This Core was rebuilt from a backup, so these tasks wait for a " +
			"person: " + strings.Join(names, ", ") + ". Check that the old Core is " +
			"off, then start each task, and turn its auto start on again.",
		Time: telem.Now(),
	}
}

// registerImEx registers s as the exporter of tasks and as the importer of every
// config type, retired types included.
func (s *Service) registerImEx() error {
	if err := s.cfg.ImEx.RegisterExporter(s); err != nil {
		return err
	}
	// Task files carry the fine-grained type ("opc_read") while export routes under
	// the coarse "task" resource type, so the importer registers per config type.
	for _, t := range s.cfg.Configs.Types() {
		if slices.Contains(s.cfg.ImExExcluded, t) {
			continue
		}
		if err := s.cfg.ImEx.RegisterImporter(t, s); err != nil {
			return err
		}
	}
	// Retired types register too so an old export fails with a retirement message
	// instead of "no importer registered".
	for t := range retiredTypes {
		if err := s.cfg.ImEx.RegisterImporter(t, s); err != nil {
			return err
		}
	}
	return nil
}

// createCommandChannel declares the built-in task command channel and returns its key.
func (s *Service) createCommandChannel(ctx context.Context) (channel.Key, error) {
	cmdCh := channel.Channel{Name: "sy_task_cmd", DataType: telem.JSONT, Virtual: true}
	if err := s.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return s.cfg.Channel.NewWriter(tx).Declare(ctx, &cmdCh)
	}); err != nil {
		return 0, err
	}
	return cmdCh.Key(), nil
}

// publishSignals publishes the changes to tasks and their actions as signals.
func (s *Service) publishSignals(ctx context.Context) error {
	if err := s.cfg.Signals.PublishTable(ctx, signals.TableConfig[Key, *Task]{
		Changes:  s.table.Changes,
		Resource: ResourceID,
		MarshalSet: func(t *Task) ([]byte, error) {
			t.Config, t.Status = nil, nil
			return signals.MarshalJSON(t)
		},
	}); err != nil {
		return err
	}
	// The Driver reads sy_task_set as task metadata, so actions take their own
	// channel.
	return s.cfg.Signals.PublishActions(ctx, signals.ActionConfig[Key, Action]{
		Name:     "sy_task_action_set",
		Actions:  s.state,
		Resource: ResourceID,
	})
}

// OnAction calls handler with each action batch that a transaction attaches, after the
// transaction commits. handler runs as a reader of gorp.DB.Observe does, so it must not
// commit on its own goroutine. The returned Disconnect removes the handler.
func (s *Service) OnAction(
	handler func(context.Context, actions.Scoped[Key, Action]),
) observe.Disconnect {
	return s.state.OnChange(handler)
}

func (s *Service) CommandChannelKey() channel.Key {
	return s.commandChannelKey
}

func (s *Service) Close() error { return s.closer.Close() }

func (s *Service) NewWriter(tx gorp.Tx) Writer {
	return Writer{
		tx:         tx,
		status:     s.cfg.Status.NewWriter(tx),
		statuses:   s.cfg.Status,
		table:      s.table,
		named:      s.indexes.named(s.table),
		handled:    s.indexes.handled(s.table),
		configs:    s.cfg.Configs,
		dispatcher: s.state.Dispatcher(),
		racks:      s.cfg.Rack.NewWriter(tx),
		guardRack:  s.guardRack,
		rackOf:     s.cfg.RackOf,
		channels:   s.cfg.Channel,
	}
}

// NumberDuplicateNames gives a free name to each stored task whose name another one
// holds at its place, and returns the renames.
func (s *Service) NumberDuplicateNames(
	ctx context.Context,
	tx gorp.Tx,
) ([]group.Rename, error) {
	return s.indexes.named(s.table).NumberDuplicates(ctx, tx)
}

// FillHandles gives each stored task with no handle one from its name.
func (s *Service) FillHandles(ctx context.Context, tx gorp.Tx) error {
	return s.indexes.handled(s.table).Fill(ctx, tx, nil)
}

// Idempotency returns the idempotency index of tasks.
func (s *Service) Idempotency() gorp.IdempotencyIndex[Key] { return s.table.Idempotency() }

func (s *Service) NewRetrieve() Retrieve {
	return Retrieve{
		indexes:   s.indexes,
		gorp:      s.table.NewRetrieve(),
		configs:   s.cfg.Configs,
		matchArcs: s.cfg.MatchArcs,
		icdUses:   s.cfg.ICDUses,
		uses:      s.cfg.DB.Uses,
		holders:   s.cfg.Holders,
	}
}

func (s *Service) guardRack(ctx gorp.Context, r *rack.Rack) error {
	exists, err := s.NewRetrieve().
		Where(And(MatchRacks(r.Key), MatchInternal(false))).
		Exists(ctx, ctx.Snapshot)
	if err != nil || !exists {
		return err
	}
	return errors.Wrapf(
		validate.ErrValidation,
		"cannot delete rack %s because it still holds tasks",
		r.Name,
	)
}

func (s *Service) onSuspectRack(ctx context.Context, rackStat rack.Outage) error {
	rackKey, err := rack.KeyFromResourceID(*rackStat.Owner)
	if err != nil {
		return err
	}
	// The read and the write share one transaction, so no status written after the read
	// is overwritten.
	return s.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		var tasks []Task
		if err := s.NewRetrieve().Where(MatchRacks(rackKey)).
			Entries(&tasks).
			Exec(ctx, tx); err != nil {
			return errors.Wrap(err, "failed to retrieve tasks on suspect rack")
		}
		reported, err := s.cfg.Status.Join[StatusDetails](
			ctx,
			tx,
			ResourceIDsFromTasks(tasks),
		)
		if err != nil {
			return errors.Wrap(err, "failed to retrieve statuses on suspect rack")
		}
		statuses := make([]Status, 0, len(tasks))
		for i, tsk := range tasks {
			if st, ok := suspectStatus(rackStat, rackKey, tsk, reported[i]); ok {
				statuses = append(statuses, st)
			}
		}
		if len(statuses) == 0 {
			return nil
		}
		return s.cfg.Status.NewWriter(tx).SetMany(ctx, &statuses)
	})
}

// suspectStatus returns the status of tsk, whose last status is prev, once the Core
// loses contact with its rack. ok is false when the status of tsk does not change.
func suspectStatus(
	rackStat rack.Outage,
	rackKey rack.Key,
	tsk Task,
	prev *Status,
) (st Status, ok bool) {
	if prev == nil || rackStat.Reported(prev.Key, prev.Time) {
		return st, false
	}
	var (
		variant     = rackStat.Variant
		message     = "Task stopped responding"
		description = fmt.Sprintf(
			"The Core lost contact with the Driver on %s while the task was running.",
			rackStat.Name,
		)
	)
	switch {
	case prev.Details.Running:
	// A start in progress never ends once its Driver is gone, and the Console
	// disables Start and Stop while a start is loading.
	case prev.Variant == status.VariantLoading:
		variant = status.VariantError
		message = "Failed to start task"
		description = fmt.Sprintf(
			"The Core lost contact with the Driver on %s while the task was starting.",
			rackStat.Name,
		)
	default:
		return st, false
	}
	// A silent rack does not undo the deploy the Driver reported, so the config hash
	// is carried across.
	return Status{
		Key:         prev.Key,
		Owner:       prev.Owner,
		Time:        telem.Now(),
		Name:        tsk.Name,
		Variant:     variant,
		Message:     message,
		Description: description,
		Details: StatusDetails{
			ConfigHash: prev.Details.ConfigHash,
			Rack:       new(rackKey),
		},
	}, true
}
