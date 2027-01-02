// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package rbac enforces role-based access control in the Core. Each user and rack holds
// one role, and the policies of that role decide what it can do.
package rbac

import (
	"context"
	"math"
	"slices"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/builtin"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/migrations"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/service"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// RolesConfig is the configuration for opening [Roles].
type RolesConfig struct {
	// Instrumentation is the Alamos instrumentation used for logging, tracing, and
	// metrics.
	//
	// [OPTIONAL] - Defaults to noop instrumentation.
	alamos.Instrumentation
	// DB is the Gorp database used to persist roles and policies.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Signals propagates role and policy changes through the Synnax signals system so
	// subscribers see RBAC updates without polling.
	//
	// [OPTIONAL] - Defaults to nil.
	Signals *signals.Provider
}

var _ config.Config[RolesConfig] = RolesConfig{}

// Override implements [config.Config].
func (c RolesConfig) Override(other RolesConfig) RolesConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.DB = override.Nil(c.DB, other.DB)
	c.Signals = override.Nil(c.Signals, other.Signals)
	return c
}

// Validate implements [config.Config].
func (c RolesConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	return v.Error()
}

// Roles holds the role and policy services and the keys of the built-in roles.
type Roles struct {
	Policy *policy.Service
	Role   *role.Service
	// Builtin holds the keys of the built-in roles.
	Builtin builtin.ProvisionResult
	closer  io.MultiCloser
}

// Close shuts down the role and policy services.
func (r *Roles) Close() error { return r.closer.Close() }

// OpenRoles opens the role and policy services, and provisions the built-in roles and
// their policies.
func OpenRoles(ctx context.Context, configs ...RolesConfig) (r *Roles, err error) {
	cfg, err := config.New(RolesConfig{}, configs...)
	if err != nil {
		return nil, err
	}
	r = &Roles{}
	cleanup, ok := service.NewOpener(ctx, &r.closer)
	defer func() { err = cleanup(err) }()
	if r.Role, err = role.OpenService(ctx, role.ServiceConfig{
		Instrumentation: cfg.Child("role"),
		DB:              cfg.DB,
		Signals:         cfg.Signals,
	}); !ok(err, r.Role) {
		return nil, err
	}
	// Policies reference roles, so the role table opens and migrates first.
	if r.Policy, err = policy.OpenService(ctx, policy.ServiceConfig{
		Instrumentation: cfg.Child("policy"),
		DB:              cfg.DB,
		Signals:         cfg.Signals,
		Role:            r.Role,
	}); !ok(err, r.Policy) {
		return nil, err
	}
	if r.Builtin, err = builtin.Provision(ctx, cfg.DB, r.Policy, r.Role); err != nil {
		return nil, err
	}
	return r, nil
}

// ServiceConfig is the configuration for creating a [Service].
type ServiceConfig struct {
	// Instrumentation is the Alamos instrumentation used for logging, tracing, and
	// metrics.
	//
	// [OPTIONAL] - Defaults to noop instrumentation.
	alamos.Instrumentation
	// DB is the Gorp database that holds the legacy permission migration namespace.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Roles holds the roles and policies that the service enforces.
	//
	// [REQUIRED]
	Roles *Roles
	// User is the user service that holds the role of each user.
	//
	// [REQUIRED]
	User *user.Service
	// Rack is the rack service that holds the role of each rack.
	//
	// [REQUIRED]
	Rack *rack.Service
	// Shipped names the records that every Core holds at a fixed key and that new
	// records use by default, such as the built-in text styles. Every subject that
	// exists can retrieve one, so a role from before a default still makes and shows
	// the records that take it. A change to one needs its access as normal.
	//
	// [OPTIONAL]
	Shipped []resource.ID
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements [config.Config].
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.DB = override.Nil(c.DB, other.DB)
	c.Roles = override.Nil(c.Roles, other.Roles)
	c.User = override.Nil(c.User, other.User)
	c.Rack = override.Nil(c.Rack, other.Rack)
	c.Shipped = override.Slice(c.Shipped, other.Shipped)
	return c
}

// Validate implements [config.Config].
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("roles", c.Roles)
	v.NotNil("user", c.User)
	v.NotNil("rack", c.Rack)
	return v.Error()
}

// Service enforces access control on the role that each user and rack holds.
type Service struct {
	*Roles
	cfg ServiceConfig
}

// NewService creates a Service. It runs the migrations that give each stored user one
// role.
func NewService(ctx context.Context, configs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, configs...)
	if err != nil {
		return nil, err
	}
	s := &Service{Roles: cfg.Roles, cfg: cfg}
	if err := gorp.Migrate(ctx, gorp.MigrateConfig{
		Instrumentation: cfg.Instrumentation,
		DB:              cfg.DB,
		Namespace:       "RBAC",
		Migrations: migrations.New(migrations.Config{
			User:    cfg.User,
			Role:    s.Role,
			Policy:  s.Policy,
			Builtin: s.Builtin,
		}),
	}); err != nil {
		return nil, err
	}
	return s, nil
}

// RolesOf returns the keys of the roles that the subjects hold, as seen by snap. A
// subject is a user or a rack, and holds one role. RolesOf returns a validation error
// for a subject of any other type, and query.ErrNotFound when a subject does not exist.
func (s *Service) RolesOf(
	ctx context.Context,
	snap gorp.Snapshot,
	subjects ...resource.ID,
) ([]role.Key, error) {
	roles := make([]role.Key, 0, len(subjects))
	for _, subject := range subjects {
		r, err := s.roleOf(ctx, snap, subject)
		if err != nil {
			return nil, err
		}
		roles = append(roles, r)
	}
	return lo.Uniq(roles), nil
}

func (s *Service) roleOf(
	ctx context.Context,
	snap gorp.Snapshot,
	subject resource.ID,
) (role.Key, error) {
	switch subject.Type {
	case resource.TypeUser:
		return s.userRole(ctx, snap, subject)
	case resource.TypeRack:
		key, err := rack.KeyFromResourceID(subject)
		if err != nil {
			return uuid.Nil(), err
		}
		var r rack.Rack
		if err := s.cfg.Rack.NewRetrieve().
			Where(rack.MatchKeys(key)).
			Entry(&r).
			Exec(ctx, snap); err != nil {
			return uuid.Nil(), err
		}
		return r.Role, nil
	case resource.TypeArc, resource.TypeBuiltin, resource.TypeChannel,
		resource.TypeDevice, resource.TypeFramer, resource.TypeGroup,
		resource.TypeLabel, resource.TypeLineplot, resource.TypeLog, resource.TypeNode,
		resource.TypePanel, resource.TypePolicy, resource.TypeProject,
		resource.TypeRange, resource.TypeRole,
		resource.TypeSchematic, resource.TypeSchematicSymbol, resource.TypeStatus,
		resource.TypeTable, resource.TypeTask, resource.TypeVideo, resource.TypeView,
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
		return uuid.Nil(), errors.Wrapf(
			validate.ErrValidation,
			"subject %s cannot hold a role",
			subject,
		)
	}
}

func (s *Service) userRole(
	ctx context.Context,
	snap gorp.Snapshot,
	subject resource.ID,
) (role.Key, error) {
	key, err := user.KeyFromResourceID(subject)
	if err != nil {
		return uuid.Nil(), err
	}
	var u user.User
	if err := s.cfg.User.NewRetrieve().
		Where(user.MatchKeys(key)).
		Entry(&u).
		Exec(ctx, snap); err != nil {
		return uuid.Nil(), err
	}
	return u.Role, nil
}

// NewPolicyRetrieve opens a policy retrieve whose [policy.MatchSubjects] filters read
// the roles of each subject through [Service.RolesOf].
func (s *Service) NewPolicyRetrieve() policy.Retrieve {
	return s.Policy.NewRetrieve().ResolveRolesWith(s.RolesOf)
}

// Rights are what a subject can do, by the policies that it held when Rights was read.
type Rights struct {
	subject  access.Subject
	policies []policy.Policy
	// shipped is ServiceConfig.Shipped, or nil for a subject that does not exist.
	shipped []resource.ID
}

// Subject returns the subject that holds the rights.
func (r Rights) Subject() access.Subject { return r.subject }

// Policies returns the policies of the subject's role, or for a narrowed subject the
// part of them that its scope allows too.
func (r Rights) Policies() []policy.Policy { return r.policies }

// Allows reports whether the subject can do action to the record with id, as Enforce
// decides it.
func (r Rights) Allows(action access.Action, id resource.ID) bool {
	return r.Allowed(action)(id)
}

// Allowed returns a function that reports whether the subject can do action to a
// record. Use it to check many records.
func (r Rights) Allowed(action access.Action) func(resource.ID) bool {
	return newGrants(r, action, math.MaxInt).covers
}

// Rights returns the rights of subject. It reads the policies once. A subject that does
// not exist holds no policies, and can retrieve only its own ID.
func (e *Enforcer) Rights(ctx context.Context, subject access.Subject) (Rights, error) {
	roles, err := e.svc.RolesOf(ctx, e.snap, subject.ID())
	if errors.Is(err, query.ErrNotFound) {
		return Rights{subject: subject}, nil
	}
	if err != nil {
		return Rights{}, err
	}
	var policies []policy.Policy
	if err := e.svc.Policy.NewRetrieve().
		Where(policy.MatchRoles(roles...)).
		Entries(&policies).
		Exec(ctx, e.snap); err != nil {
		return Rights{}, err
	}
	if scope := subject.Scope(); scope != nil {
		policies = narrow(policies, *scope)
	}
	return Rights{
		subject:  subject,
		policies: policies,
		shipped:  e.svc.cfg.Shipped,
	}, nil
}

// grantTypes are the types of the records that decide what a subject may do.
var grantTypes = []resource.Type{
	resource.TypeUser,
	resource.TypeRole,
	resource.TypePolicy,
}

var retrieveOnly = []access.Action{access.ActionRetrieve}

// narrow returns the part of policies that scope allows too. Only a retrieve is left on
// the records of grantTypes, so a narrowed subject cannot widen itself.
func narrow(policies []policy.Policy, scope auth.Scope) []policy.Policy {
	var narrowed []policy.Policy
	add := func(p policy.Policy, objects []resource.ID, actions []access.Action) {
		if len(objects) == 0 || len(actions) == 0 {
			return
		}
		p.Objects, p.Actions = objects, actions
		narrowed = append(narrowed, p)
	}
	for _, p := range policies {
		for _, allowed := range scope.Permissions {
			actions := lo.Intersect(p.Actions, allowed.Actions)
			objects := lo.Filter(p.Objects, func(id resource.ID, _ int) bool {
				return slices.Contains(allowed.Types, id.Type)
			})
			readable, rest := lo.FilterReject(
				objects,
				func(id resource.ID, _ int) bool {
					return slices.Contains(grantTypes, id.Type)
				},
			)
			add(p, rest, actions)
			add(p, readable, lo.Intersect(actions, retrieveOnly))
		}
	}
	return narrowed
}

// Enforcer decides access from the policies of a subject's role. A subject can always
// retrieve the records of ServiceConfig.Shipped, and unless a scope narrows it, its own
// record and the policies of its role.
type Enforcer struct {
	svc  *Service
	snap gorp.Snapshot
}

func (s *Service) NewEnforcer(snap gorp.Snapshot) *Enforcer {
	return &Enforcer{svc: s, snap: snap}
}

// Enforce allows the request when the policies of the subject's role cover every
// object for the action, and returns an error wrapping access.ErrDenied otherwise. A
// subject that does not exist holds no policies.
func (e *Enforcer) Enforce(ctx context.Context, req access.Request) error {
	rights, err := e.Rights(ctx, req.Subject)
	if err != nil {
		return err
	}
	denied, ok := firstDenied(req, rights)
	if !ok {
		return nil
	}
	return access.Denied(req.Subject, req.Action, denied)
}

// Allowed returns a function that reports whether the policies of the subject's role
// cover an object for the action. It reads the policies once, when Allowed is called. A
// subject that does not exist holds no policies.
func (e *Enforcer) Allowed(
	ctx context.Context,
	subject access.Subject,
	action access.Action,
) (func(resource.ID) bool, error) {
	rights, err := e.Rights(ctx, subject)
	if err != nil {
		return nil, err
	}
	return rights.Allowed(action), nil
}

// firstDenied returns the first object in the request that rights do not cover, and
// whether there was one. A request is allowed only when every object is covered.
func firstDenied(req access.Request, rights Rights) (resource.ID, bool) {
	g := newGrants(rights, req.Action, len(req.Objects))
	for _, obj := range req.Objects {
		if !g.covers(obj) {
			return obj, true
		}
	}
	return resource.ID{}, false
}

// linearCoverLimit is the most objects checked or granted for which grants scans the
// policies instead of building sets. A scan of a small policy allocates nothing.
const linearCoverLimit = 16

// grants is what the rights of a subject grant it for one action.
type grants struct {
	rights Rights
	action access.Action
	// own is true when the subject retrieves its policies with no grant.
	own bool
	// types and ids are nil when grants scans rights. Else types holds each type that a
	// policy grants, and ids holds each other record that rights cover.
	types set.Set[resource.Type]
	ids   set.Set[resource.ID]
}

// newGrants returns the grants of rights for action, to cover about checks objects.
func newGrants(rights Rights, action access.Action, checks int) grants {
	g := grants{
		rights: rights,
		action: action,
		own:    action == access.ActionRetrieve && rights.subject.Scope() == nil,
	}
	granted := 0
	for _, p := range rights.policies {
		granted += len(p.Objects) + 1
	}
	if min(checks, granted) <= linearCoverLimit {
		return g
	}
	g.types = make(set.Set[resource.Type])
	g.ids = make(set.Set[resource.ID], granted)
	if action == access.ActionRetrieve {
		g.ids.Add(rights.shipped...)
	}
	for _, p := range rights.policies {
		if g.own {
			g.ids.Add(p.ResourceID())
		}
		if !slices.Contains(p.Actions, action) {
			continue
		}
		for _, o := range p.Objects {
			if o.IsType() {
				g.types.Add(o.Type)
			} else {
				g.ids.Add(o)
			}
		}
	}
	return g
}

// covers returns whether a policy allows the action on obj, by its ID or by its type,
// or whether the subject retrieves itself, one of its policies, or a shipped record.
func (g grants) covers(obj resource.ID) bool {
	if g.action == access.ActionRetrieve && g.rights.subject.Is(obj) {
		return true
	}
	if g.ids != nil {
		return g.types.Contains(obj.Type) || g.ids.Contains(obj)
	}
	for _, p := range g.rights.policies {
		if g.own && obj.Type == resource.TypePolicy && obj == p.ResourceID() {
			return true
		}
		if !slices.Contains(p.Actions, g.action) {
			continue
		}
		for _, o := range p.Objects {
			if o.Type == obj.Type && (o.IsType() || o.Key == obj.Key) {
				return true
			}
		}
	}
	return g.action == access.ActionRetrieve && slices.Contains(g.rights.shipped, obj)
}

// SameAccess returns whether the policies a and b of one subject grant the same access.
// It compares the key, objects, and actions of each policy in order, since only these
// grant access. A reorder can report a change, but lists that grant different access
// never report the same.
func SameAccess(a, b []policy.Policy) bool {
	return slices.EqualFunc(a, b, func(x, y policy.Policy) bool {
		return x.Key == y.Key &&
			slices.Equal(x.Objects, y.Objects) &&
			slices.Equal(x.Actions, y.Actions)
	})
}
