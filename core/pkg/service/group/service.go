// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package group stores groups, the named folders that organize other records in a tree.
// The scope of a group sets which types of record it can hold.
package group

import (
	"context"
	"io"
	"maps"
	"slices"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/group/versions"
	groupv1 "github.com/synnaxlabs/synnax/pkg/service/group/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// MoveMembers moves the records in groups that belong to the top parent of their group,
// in tx, after groups move under the top parent top. groups holds each moved group and
// every group under it.
type MoveMembers func(
	ctx context.Context,
	tx gorp.Tx,
	groups []Key,
	top *resource.ID,
) error

// NameRule returns name as a group stores it, or a validation error when a group of its
// scope cannot hold it.
type NameRule func(name string) (string, error)

// DeleteMembers deletes the records in groups that would keep the groups from being
// deleted, in tx, before the delete of groups. Every group of groups has one scope.
type DeleteMembers func(ctx context.Context, tx gorp.Tx, groups []Key) error

type ServiceConfig struct {
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL]
	alamos.Instrumentation
	// DB is the database that stores the groups.
	//
	// [REQUIRED]
	DB *gorp.DB
	// MoveMembers runs in each write that moves groups under a new top parent. Nil
	// means no record belongs to the top parent of its group.
	//
	// [OPTIONAL]
	MoveMembers MoveMembers
	// NameRules holds the rule of the names of the groups of each scope that has one,
	// and each namespaced scope needs one. Each create of a group of the scope runs it,
	// and each change of its name.
	//
	// [REQUIRED] - For each namespaced scope.
	NameRules map[resource.Type]NameRule
	// DeleteMembers maps a scope to the hook that each delete of its groups runs first.
	// A delete of a group whose scope has no hook removes only an empty group.
	//
	// [OPTIONAL]
	DeleteMembers map[resource.Type]DeleteMembers
	// Builtins holds the groups that the Core ships. Each one keeps its name in
	// Service.NumberDuplicateNames.
	//
	// [OPTIONAL]
	Builtins []Key
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.DB = override.Nil(c.DB, other.DB)
	c.MoveMembers = override.Nil(c.MoveMembers, other.MoveMembers)
	c.NameRules = override.Nil(c.NameRules, other.NameRules)
	c.DeleteMembers = override.Nil(c.DeleteMembers, other.DeleteMembers)
	c.Builtins = override.Slice(c.Builtins, other.Builtins)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	for _, scope := range slices.Sorted(maps.Keys(memberRules)) {
		if memberRules[scope].namespaced {
			v.NotNil("name_rules."+string(scope), c.NameRules[scope])
		}
	}
	return v.Error()
}

type Service struct {
	cfg     ServiceConfig
	signals io.Closer
	table   *gorp.Table[Key, *Group]
	indexes indexes
	// siblings holds the index of the names of the groups of each scope.
	siblings map[resource.Type]siblingIndex
	// handles holds the index of the handles of the groups of each scope.
	handles map[resource.Type]siblingIndex
	state   *actions.State[Key, Action]
}

func OpenService(ctx context.Context, configs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, configs...)
	if err != nil {
		return nil, err
	}
	s := &Service{
		cfg:      cfg,
		indexes:  newIndexes(),
		siblings: newSiblingIndexes(),
		handles:  newHandleIndexes(),
		state:    actions.NewState[Key, Action](cfg.DB),
	}
	indexes := s.indexes.all()
	for _, scope := range slices.Sorted(maps.Keys(s.siblings)) {
		indexes = append(indexes, s.siblings[scope], s.handles[scope])
	}
	if s.table, err = gorp.OpenTable(ctx, gorp.TableConfig[Key, *Group]{
		DB:         cfg.DB,
		Name:       tableName,
		Indexes:    indexes,
		References: s.indexes.references(),
		Migrations: versions.Migrations,
		// A key is random or made from what the group stands for, so no other group
		// takes the key of a deleted one.
		Issued:          func(k Key) bool { return k != uuid.Nil() },
		Instrumentation: cfg.Instrumentation,
	}); err != nil {
		return nil, err
	}
	return s, nil
}

// BuiltinDeleteMigration returns a migration that deletes every group with the builtin
// scope. The service layer runs it after the ontology drop.
func (s *Service) BuiltinDeleteMigration() gorp.Migration {
	return migrate.New(
		"v61_delete_builtin_groups",
		func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
			return s.table.NewDelete().
				Where(gorp.Match(func(_ gorp.Context, g *Group) (bool, error) {
					return g.Scope == resource.TypeBuiltin, nil
				})).
				Exec(ctx, tx)
		},
	)
}

// ProjectFolderDeleteMigration returns a migration that deletes every project folder: a
// project group whose chain has no project at its top, such as a group that held
// projects, a group under one, or a group in a cycle. It logs a warning for each one.
// The service layer runs it after the project chain drops the group of each project.
func (s *Service) ProjectFolderDeleteMigration() gorp.Migration {
	return migrate.New(
		"v63_delete_project_folders",
		func(ctx context.Context, tx gorp.Tx, ins alamos.Instrumentation) error {
			var all []Group
			if err := gorp.BindValues(s.table.NewRetrieve(), &all).
				Exec(ctx, tx); err != nil {
				return err
			}
			parents := make(map[string]*resource.ID, len(all))
			for _, g := range all {
				parents[g.Key.String()] = g.Parent
			}
			var keys []Key
			for _, g := range all {
				if g.Scope != resource.TypeProject {
					continue
				}
				if top, ok := groupv1.TopParent(g.Parent, parents); ok &&
					top.Type == resource.TypeProject {
					continue
				}
				ins.L.Warn(
					"deleted a project folder",
					zap.Stringer("key", g.Key),
					zap.String("name", g.Name),
				)
				keys = append(keys, g.Key)
			}
			if len(keys) == 0 {
				return nil
			}
			return s.table.NewDelete().
				Where(gorp.MatchKeys[Key, *Group](keys...)).
				Exec(ctx, tx)
		},
	)
}

// CreateOrRetrieve returns the top-level group of scope named name, creating it when no
// such group exists. The rule of the scope puts name in its stored form first, and
// CreateOrRetrieve returns the error of the rule when no group can hold it. A create
// that another holder of the name refuses returns an error in which errors.As finds the
// gorp.UniqueError of the clash.
func (s *Service) CreateOrRetrieve(
	ctx context.Context,
	name string,
	scope resource.Type,
) (Group, error) {
	var g Group
	if err := s.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		w := s.NewWriter(tx)
		named := Group{Name: name, Scope: scope}
		if err := checkName(w.rules, &named); err != nil {
			return err
		}
		found, err := s.retrieveTop(ctx, tx, named.Name, scope, &g)
		if err != nil || found {
			return err
		}
		g, g.Key = named, uuid.New()
		return w.insert(ctx, &g)
	}); err != nil {
		return Group{}, err
	}
	return g, nil
}

// retrieveTop reads the top-level group of scope named name into g, and returns false
// when there is none.
func (s *Service) retrieveTop(
	ctx context.Context,
	tx gorp.Tx,
	name string,
	scope resource.Type,
	g *Group,
) (bool, error) {
	err := s.NewRetrieve().
		Where(MatchNames(name)).
		Where(MatchScopes(scope)).
		Where(MatchHasParent(false)).
		Entry(g).
		Exec(ctx, tx)
	if errors.Is(err, query.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// Idempotency returns the idempotency index of groups.
func (s *Service) Idempotency() gorp.IdempotencyIndex[Key] { return s.table.Idempotency() }

// Changes returns the changes that c made to groups.
func (s *Service) Changes(c gorp.Commit) gorp.TxReader[Key, *Group] {
	return s.table.Changes(c)
}

// Actions returns the action batches that Writer attaches to its transactions.
func (s *Service) Actions() *actions.State[Key, Action] { return s.state }

func (s *Service) NewWriter(tx gorp.Tx) Writer {
	return Writer{
		tx:         tx,
		table:      s.table,
		named:      s.named,
		handled:    s.handled,
		onMove:     s.cfg.MoveMembers,
		rules:      s.cfg.NameRules,
		onDelete:   s.cfg.DeleteMembers,
		dispatcher: s.state.Dispatcher(),
	}
}

func (s *Service) NewRetrieve() Retrieve {
	return Retrieve{
		gorp:    s.table.NewRetrieve(),
		indexes: s.indexes,
	}
}

// Children returns the ID of every record and group that sits in the group with key, as
// seen by snap. It lists only records of a resource type.
func (s *Service) Children(
	ctx context.Context,
	snap gorp.Snapshot,
	key Key,
) ([]resource.ID, error) {
	ids, err := resource.Dependents(ctx, snap, s.table, key)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(ids, func(id resource.ID) bool {
		return !id.Type.IsValid()
	}), nil
}

func (s *Service) Close() error {
	if s.signals != nil {
		return errors.Combine(s.signals.Close(), s.table.Close())
	}
	return s.table.Close()
}

type Writer struct {
	tx    gorp.Tx
	table *gorp.Table[Key, *Group]
	// named returns the table of a scope, which numbers a taken name.
	named func(resource.Type) NamedTable[Key, *Group]
	// handled returns the table of a scope, which gives a group its handle.
	handled       func(resource.Type) HandledTable[Key, *Group]
	renameIfTaken bool
	onMove        MoveMembers
	rules         map[resource.Type]NameRule
	onDelete      map[resource.Type]DeleteMembers
	dispatcher    actions.Dispatcher[Key, Action]
}

// WithDispatchKey returns a copy of the writer that stamps dispatchKey onto the
// broadcasts it emits, so the client that sent the write recognizes its own echo.
func (w Writer) WithDispatchKey(dispatchKey string) Writer {
	w.dispatcher = w.dispatcher.WithDispatchKey(dispatchKey)
	return w
}

// WithRenameIfTaken returns a copy of the writer. When rename is true, its creates give
// a free name, such as "Overview (1)", to a group whose name is taken. A scope with a
// name rule still refuses the name.
func (w Writer) WithRenameIfTaken(rename bool) Writer {
	w.renameIfTaken = rename
	return w
}

// Create creates g, assigning a new key when g.Key is zero. A group with a parent takes
// the parent's scope, and a scope that differs from the parent's is a validation error.
// A group of Tiered members that gives its scope can also sit directly under a project.
// A project group with no parent is a validation error, as a project group sits only
// under a project. The commit carries a create action that holds the stored group.
// Create returns an error wrapping validate.ErrValidation when a group with g.Key
// exists, or another one has its name in its parent.
func (w Writer) Create(ctx context.Context, g *Group) error {
	if g.Key == uuid.Nil() {
		g.Key = uuid.New()
	}
	if g.Parent != nil {
		scope, err := w.parentScope(ctx, *g.Parent, g.Scope)
		if err != nil {
			return err
		}
		if g.Scope == "" {
			g.Scope = scope
		}
		if err := checkScope(*g, scope); err != nil {
			return err
		}
	}
	if err := checkName(w.rules, g); err != nil {
		return err
	}
	return w.insert(ctx, g)
}

// insert creates g, whose name the rule of its scope has checked.
func (w Writer) insert(ctx context.Context, g *Group) error {
	if err := g.Validate(); err != nil {
		return err
	}
	if err := checkProjectParent(*g); err != nil {
		return err
	}
	if err := w.handled(g.Scope).Take(ctx, w.tx, g, w.renameIfTaken); err != nil {
		return err
	}
	named := w.named(g.Scope)
	_, ruled := w.rules[g.Scope]
	named.RenameIfTaken = w.renameIfTaken && !ruled
	if err := named.Create(ctx, w.tx, g); err != nil {
		return err
	}
	w.dispatcher.Attach(w.tx, g.Key, NewCreateAction(CreatePayload{Group: *g}))
	return nil
}

// Apply applies the actions to the group with the given key and attaches them to the
// transaction of w, so its commit broadcasts them with the dispatch key of w. A set
// parent action follows the rules of SetParent. Apply returns an error wrapping
// validate.ErrValidation when an action is a create, the result fails to decode or
// validate, or a move breaks a rule, and an error wrapping query.ErrNotFound when no
// group has the key.
func (w Writer) Apply(ctx context.Context, key Key, acts ...Action) error {
	var (
		top    *resource.ID
		moved  bool
		stored string
	)
	if err := w.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Group](key)).
		ChangeErr(func(ctx gorp.Context, g *Group) (*Group, error) {
			next, err := Reduce(*g, acts...)
			if err != nil {
				return nil, err
			}
			// A name that the upgrade kept stays writable while it does not change.
			if next.Name != g.Name {
				if err := checkName(w.rules, &next); err != nil {
					return nil, err
				}
			}
			if err := w.handled(g.Scope).CheckChange(g, &next); err != nil {
				return nil, err
			}
			stored = next.Name
			if err := next.Validate(); err != nil {
				return nil, err
			}
			if sameID(g.Parent, next.Parent) {
				return &next, nil
			}
			if err = checkProjectParent(next); err != nil {
				return nil, err
			}
			var scope resource.Type
			if next.Parent != nil {
				if scope, err = w.parentScope(
					ctx,
					*next.Parent,
					next.Scope,
				); err != nil {
					return nil, err
				}
			}
			if top, moved, err = w.checkMove(ctx, *g, next.Parent); err != nil {
				return nil, err
			}
			if next.Parent != nil {
				if err := checkScope(next, scope); err != nil {
					return nil, err
				}
			}
			return &next, nil
		}).
		Exec(ctx, w.tx); err != nil {
		return SiblingError(err)
	}
	if moved {
		if err := w.moveMembers(ctx, []Key{key}, top); err != nil {
			return err
		}
	}
	w.dispatcher.Attach(w.tx, key, withName(acts, stored)...)
	return nil
}

// withName returns acts with the value of each set of the name replaced by name, so the
// broadcast carries the name that the group stores.
func withName(acts []Action, name string) []Action {
	cloned := false
	for i, a := range acts {
		if a.Set == nil || !slices.Equal(a.Set.Path, []string{"name"}) ||
			a.Set.Value == name {
			continue
		}
		if !cloned {
			acts, cloned = slices.Clone(acts), true
		}
		p := *a.Set
		p.Value = name
		acts[i].Set = &p
	}
	return acts
}

// checkName puts the name of g in the form that the rule of its scope in rules stores,
// and returns the error of the rule when g cannot hold the name. A scope with no rule
// takes any name.
func checkName(rules map[resource.Type]NameRule, g *Group) error {
	rule, ok := rules[g.Scope]
	if !ok {
		return nil
	}
	name, err := rule(g.Name)
	if err != nil {
		return err
	}
	g.Name = name
	return nil
}

// SetParent moves the groups with keys under parent, or to the top level when parent is
// nil, by applying a set parent action to each. Each group's scope must match the scope
// of parent, except that a group of Tiered members can also move under a project. A
// project group cannot move to the top level. A group that holds a rack or device
// cannot move under a new top parent. A move under a new top parent runs the
// MoveMembers hook.
func (w Writer) SetParent(ctx context.Context, parent *resource.ID, keys ...Key) error {
	act := NewSetParentAction(SetParentPayload{Parent: parent})
	for _, k := range keys {
		if err := w.Apply(ctx, k, act); err != nil {
			return err
		}
	}
	return nil
}

// parentScope returns the scope that a group of the given scope takes under parent: the
// scope of a parent group, and device for a rack. Under a project, a group of a tiered
// scope keeps its scope, and any other group takes project.
func (w Writer) parentScope(
	ctx context.Context,
	parent resource.ID,
	scope resource.Type,
) (resource.Type, error) {
	switch parent.Type {
	case resource.TypeProject:
		if tieredScope(scope) {
			return scope, nil
		}
		return resource.TypeProject, nil
	case resource.TypeRack:
		return resource.TypeDevice, nil
	case resource.TypeGroup:
		key, err := KeyFromResourceID(parent)
		if err != nil {
			return "", validate.PathedError(err, "parent")
		}
		var p Group
		if err = gorp.BindValue(w.table.NewRetrieve().
			Where(gorp.MatchKeys[Key, *Group](key)), &p).
			Exec(ctx, w.tx); err != nil {
			if errors.Is(err, query.ErrNotFound) {
				return "", validate.PathedError(errors.Wrapf(
					validate.ErrValidation, "group %s does not exist", key,
				), "parent")
			}
			return "", err
		}
		return p.Scope, nil
	case resource.TypeArc, resource.TypeBuiltin, resource.TypeChannel,
		resource.TypeDevice, resource.TypeFramer, resource.TypeLabel,
		resource.TypeLineplot, resource.TypeLog, resource.TypeNode, resource.TypePanel,
		resource.TypePolicy, resource.TypeRange, resource.TypeRole,
		resource.TypeSchematic, resource.TypeSchematicSymbol,
		resource.TypeStatus, resource.TypeTable, resource.TypeTask, resource.TypeUser,
		resource.TypeVideo, resource.TypeView,
		resource.TypeEtherCATMaster, resource.TypeEtherCATSlave,
		resource.TypeHTTPServer, resource.TypeLabjackDevice, resource.TypeModbusServer,
		resource.TypeNIChassis, resource.TypeNIDevice, resource.TypeOPCUAServer,
		resource.TypeArcFolder, resource.TypeSecret, resource.TypeCertificate,
		resource.TypeCommit, resource.TypeCoreLink, resource.TypeSiftEnvironment,
		resource.TypeGitRemote, resource.TypeRetentionRule,
		resource.TypeReplicationRule, resource.TypeReplicationDestination,
		resource.TypeReplicationPolicy,
		resource.TypeColor, resource.TypeICD, resource.TypeEnumeration,
		resource.TypeScale,
		resource.TypeTextStyle,
		resource.TypeMqttBroker,
		resource.TypeKafkaCluster,
		resource.TypeTCPServer,
		resource.TypeUDPSocket,
		resource.TypeSerialPort,
		resource.TypeCANBus,
		resource.TypeWebsocketServer,
		resource.TypeLogixController,
		resource.TypeRTSPCamera,
		resource.TypeCalculation:
		fallthrough
	default:
		return "", validate.PathedError(errors.Wrapf(
			validate.ErrValidation,
			"must be a group, project, or rack, got %q",
			parent.Type,
		), "parent")
	}
}

// checkProjectParent returns a validation error when g is a project group with no
// parent, as a project group sits only under a project.
func checkProjectParent(g Group) error {
	if g.Parent != nil || g.Scope != resource.TypeProject {
		return nil
	}
	return validate.PathedError(errors.Wrap(
		validate.ErrValidation,
		"a project group sits only under a project",
	), "parent")
}

func checkScope(g Group, parentScope resource.Type) error {
	if g.Scope == parentScope {
		return nil
	}
	return validate.PathedError(errors.Wrapf(
		validate.ErrValidation,
		"a %s group cannot sit under a %s parent",
		g.Scope,
		parentScope,
	), "parent")
}

// Delete deletes the groups with keys. It first runs the DeleteMembers hook of each
// scope of the groups. The commit sends no action batch on the deleted groups. It
// returns a validation error when a group still holds a member or a group that keys
// does not name. A record that only uses a group, such as a task that puts its new
// channels there, is no member: the delete rule of its reference applies.
func (w Writer) Delete(ctx context.Context, keys ...Key) error {
	if err := w.deleteMembers(ctx, keys); err != nil {
		return err
	}
	named := set.New(
		lo.Map(keys, func(k Key, _ int) string { return gorp.FormatKey(k) })...,
	)
	if err := w.table.NewDelete().
		Where(gorp.MatchKeys[Key, *Group](keys...)).
		Guard(func(ctx gorp.Context, g *Group) error {
			deps, err := w.table.Dependents(ctx, ctx.Snapshot, g.Key)
			if err != nil {
				return err
			}
			for _, d := range deps {
				if d.Kind == gorp.Use {
					continue
				}
				if d.Holder.Table == string(resource.TypeGroup) &&
					named.Contains(d.Holder.Key) {
					continue
				}
				return errors.Wrapf(
					validate.ErrValidation,
					"cannot delete group %s because it is not empty",
					g.Name,
				)
			}
			return nil
		}).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	w.dispatcher.Drop(w.tx, keys...)
	return nil
}

// deleteMembers runs the DeleteMembers hook of each scope of the groups with keys, on
// the groups of that scope.
func (w Writer) deleteMembers(ctx context.Context, keys []Key) error {
	if len(w.onDelete) == 0 {
		return nil
	}
	var groups []Group
	if err := gorp.BindValues(w.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Group](keys...)).
		SkipMissingKeys(), &groups).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	byScope := make(map[resource.Type][]Key)
	for _, g := range groups {
		if _, ok := w.onDelete[g.Scope]; ok {
			byScope[g.Scope] = append(byScope[g.Scope], g.Key)
		}
	}
	for _, scope := range slices.Sorted(maps.Keys(byScope)) {
		if err := w.onDelete[scope](ctx, w.tx, byScope[scope]); err != nil {
			return err
		}
	}
	return nil
}

// Rename renames the group with the given key by applying a set of the name.
func (w Writer) Rename(ctx context.Context, key Key, name string) error {
	return w.Apply(
		ctx,
		key,
		NewSetAction(SetPayload{Path: []string{"name"}, Value: name}),
	)
}
