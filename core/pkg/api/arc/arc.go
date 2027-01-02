// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package arc exposes Arc programs and their folders to clients of the Core API.
// Clients also compile programs and connect to the Arc language server through it.
package arc

import (
	"context"
	"maps"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	arctransport "github.com/synnaxlabs/arc/lsp/transport"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	arctask "github.com/synnaxlabs/synnax/pkg/service/arc/task"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/synnax/pkg/service/framer/calculation/graph"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/move"
	"github.com/synnaxlabs/synnax/pkg/service/task/provision"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

type (
	Arc = arc.Arc
)

// ServiceConfig is the configuration for the Arc API service.
type ServiceConfig struct {
	// DB holds the channels and modules that compilation reads. Compilation reads it as
	// resolver.CompileConsistent describes.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Instrumentation for logging, tracing, and metrics.
	//
	// [OPTIONAL] - Defaults to noop instrumentation.
	alamos.Instrumentation
	// Arc stores and runs Arc automations.
	//
	// [REQUIRED]
	Arc *arc.Service
	// Status stores and retrieves statuses.
	//
	// [REQUIRED]
	Status *status.Service
	// Channel retrieves and compiles the calculated channels that an automation
	// reads.
	//
	// [REQUIRED]
	Channel *channel.Service
	// Calculation holds the calculation of each calculated channel that an automation
	// reads.
	//
	// [REQUIRED]
	Calculation *calculation.Service
	// RBAC reads the access of the subject of each LSP stream.
	//
	// [REQUIRED]
	RBAC *rbac.Service
	// DispatchChannel is the bound channel dispatch route. The LSP renames channels
	// through it, so an editor rename is checked as any other rename is.
	//
	// [REQUIRED]
	DispatchChannel freighter.UnaryHandler[
		apichannel.DispatchRequest,
		apichannel.DispatchResponse,
	]
	// Stopper stops the running tasks of a delete.
	//
	// [REQUIRED]
	Stopper *task.Stopper
	// Provision knows which channels a deploy of a task changes.
	//
	// [REQUIRED]
	Provision *provision.Service
	// Move knows which channels a deploy can take from other tasks.
	//
	// [REQUIRED]
	Move *move.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.DB = override.Nil(c.DB, other.DB)
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.Arc = override.Nil(c.Arc, other.Arc)
	c.Status = override.Nil(c.Status, other.Status)
	c.Channel = override.Nil(c.Channel, other.Channel)
	c.Calculation = override.Nil(c.Calculation, other.Calculation)
	c.RBAC = override.Nil(c.RBAC, other.RBAC)
	c.DispatchChannel = override.Nil(c.DispatchChannel, other.DispatchChannel)
	c.Stopper = override.Nil(c.Stopper, other.Stopper)
	c.Provision = override.Nil(c.Provision, other.Provision)
	c.Move = override.Nil(c.Move, other.Move)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("arc", c.Arc)
	v.NotNil("status", c.Status)
	v.NotNil("channel", c.Channel)
	v.NotNil("calculation", c.Calculation)
	v.NotNil("rbac", c.RBAC)
	v.NotNil("dispatch_channel", c.DispatchChannel)
	v.NotNil("stopper", c.Stopper)
	v.NotNil("provision", c.Provision)
	v.NotNil("move", c.Move)
	return v.Error()
}

type Service struct {
	db              *gorp.DB
	internal        *arc.Service
	status          *status.Service
	channel         *channel.Service
	calculation     *calculation.Service
	rbac            *rbac.Service
	dispatchChannel freighter.UnaryHandler[
		apichannel.DispatchRequest,
		apichannel.DispatchResponse,
	]
	stopper   *task.Stopper
	provision *provision.Service
	move      *move.Service
	alamos.Instrumentation
}

func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{
		db:              cfg.DB,
		Instrumentation: cfg.Instrumentation,
		internal:        cfg.Arc,
		status:          cfg.Status,
		channel:         cfg.Channel,
		calculation:     cfg.Calculation,
		rbac:            cfg.RBAC,
		dispatchChannel: cfg.DispatchChannel,
		stopper:         cfg.Stopper,
		provision:       cfg.Provision,
		move:            cfg.Move,
	}, nil
}

type (
	CreateRequest struct {
		Arcs []Arc `json:"arcs"`
		// DispatchKey is stamped onto the create broadcasts so the sender skips its
		// echo.
		DispatchKey string `json:"dispatch_key"`
	}
	CreateResponse struct {
		Arcs []Arc `json:"arcs"`
	}
)

var _ bind.Returns = CreateResponse{}

// Returned implements bind.Returns.
func (r CreateResponse) Returned() []resource.ID {
	return lo.Map(r.Arcs, func(a Arc, _ int) resource.ID { return a.ResourceID() })
}

// Replay reads back the Arcs of a create that carried an idempotency key.
func (s *Service) Replay() bind.Replay[CreateResponse, arc.Key] {
	return bind.Replay[CreateResponse, arc.Key]{
		Index: s.internal.Idempotency(),
		Keys: func(res CreateResponse) []arc.Key {
			return lo.Map(res.Arcs, func(a Arc, _ int) arc.Key { return a.GorpKey() })
		},
		Retrieve: func(
			ctx context.Context,
			tx gorp.Tx,
			rec gorp.IdempotencyRecord[arc.Key],
		) (CreateResponse, error) {
			var res CreateResponse
			if err := s.internal.NewRetrieve().
				Where(arc.MatchKeys(rec.Keys...)).
				Entries(&res.Arcs).
				Exec(ctx, tx); err != nil {
				return CreateResponse{}, err
			}
			for i := range res.Arcs {
				res.Arcs[i] = materialize(res.Arcs[i])
			}
			return res, nil
		},
	}
}

func (s *Service) Create(
	ctx context.Context,
	tx gorp.Tx,
	req CreateRequest,
) (CreateResponse, error) {
	if err := s.internal.NewWriter(tx).
		WithDispatchKey(req.DispatchKey).
		CreateMany(ctx, &req.Arcs); err != nil {
		return CreateResponse{}, err
	}
	for i := range req.Arcs {
		req.Arcs[i] = materialize(req.Arcs[i])
	}
	return CreateResponse{Arcs: req.Arcs}, nil
}

type DeleteRequest struct {
	Keys []arc.Key `json:"keys"`
}

// PrepareDelete stops the running tasks of the Arcs in req and waits for them to stop,
// for at most the timeout of the Stopper in total. PrepareDelete returns
// access.ErrDenied, and stops nothing, when the subject cannot delete an Arc in req or
// one of its tasks.
func (s *Service) PrepareDelete(
	ctx context.Context,
	req DeleteRequest,
) (struct{}, error) {
	var taskKeys []task.Key
	if err := s.db.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
		if taskKeys, err = s.internal.TaskKeys(ctx, snap, req.Keys...); err != nil {
			return err
		}
		return s.rbac.NewEnforcer(snap).Enforce(ctx, access.Request{
			Subject: auth.GetSubject(ctx),
			Action:  access.ActionDelete,
			Objects: append(arc.ResourceIDs(req.Keys), task.ResourceIDs(taskKeys)...),
		})
	}); err != nil {
		return struct{}{}, err
	}
	return struct{}{}, s.stopper.Stop(ctx, taskKeys)
}

// Delete deletes the Arcs in req and their tasks. Run PrepareDelete first to stop the
// tasks.
func (s *Service) Delete(
	ctx context.Context,
	tx gorp.Tx,
	req DeleteRequest,
	_ struct{},
) (struct{}, error) {
	return struct{}{}, s.internal.NewWriter(tx).Delete(ctx, req.Keys...)
}

// DispatchRequest carries a sequence of collaborative-edit actions to relay to the
// other clients editing a single arc.
type DispatchRequest = actions.DispatchRequest[arc.Key, arc.Action]

// DispatchResponse is the response to a dispatch. Its actions are always empty, as the
// Core broadcasts the actions that it adds.
type DispatchResponse = actions.DispatchResponse[arc.Action]

// Dispatch applies the action sequence to the arc in tx. Subscribers to the arc action
// signals receive the sequence after the transaction commits.
func (s *Service) Dispatch(
	ctx context.Context,
	tx gorp.Tx,
	req DispatchRequest,
) (DispatchResponse, error) {
	return actions.NoneAdded[arc.Action](
		s.internal.NewWriter(tx).
			WithDispatchKey(req.DispatchKey).
			Apply(ctx, req.Key, req.Actions...),
	)
}

type (
	// UpdateTaskRequest changes the arc's task. A nil field stays as it is.
	UpdateTaskRequest struct {
		// Key is the key of the arc.
		Key arc.Key `json:"key"`
		// Rack binds the arc to the rack.
		Rack *rack.Key `json:"rack,omitempty"`
		// Unbind removes the arc from its rack, deleting its task.
		Unbind bool `json:"unbind,omitempty"`
		// Performance sets how closely the task's runtime holds timer deadlines.
		Performance *arctask.Performance `json:"performance,omitempty"`
		// AutoStart sets whether the task starts when its Driver starts.
		AutoStart *bool `json:"auto_start,omitempty"`
		// UseUnits makes the arc read each channel in the unit of the channel, also one
		// that got its unit after the arc first used it.
		UseUnits bool `json:"use_units,omitempty"`
	}
	// UpdateTaskResponse carries the arc's task, or a null Task after an unbind.
	UpdateTaskResponse struct {
		Task *task.Task `json:"task"`
	}
)

// PrepareUpdateTask compiles the arc of req before UpdateTask opens its transaction, as
// resolver.RetryChanged does. An unbind compiles nothing. It returns the error of
// arc.TaskUpdate.Validate, or an error wrapping validate.ErrValidation when an unbind
// sets UseUnits, and compiles nothing, when req is malformed. It returns
// access.ErrDenied, and compiles nothing, when the subject cannot retrieve the arc. It
// returns query.ErrNotFound when the arc to compile does not exist, and an error
// wrapping validate.ErrValidation when the arc must use units with which it does not
// compile.
func (s *Service) PrepareUpdateTask(
	ctx context.Context,
	req UpdateTaskRequest,
) (arc.Build, error) {
	v := validate.New()
	v.Exec(req.update(arc.Build{}).Validate)
	v.Ternary("use_units", req.Unbind && req.UseUnits, "must be empty when unbinding")
	if err := v.Error(); err != nil || req.Unbind {
		return arc.Build{}, err
	}
	if err := s.db.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		return s.rbac.NewEnforcer(snap).Enforce(ctx, access.Request{
			Subject: auth.GetSubject(ctx),
			Action:  access.ActionRetrieve,
			Objects: []resource.ID{arc.ResourceID(req.Key)},
		})
	}); err != nil {
		return arc.Build{}, err
	}
	return resolver.RetryChanged(ctx, func() (arc.Build, error) {
		if req.UseUnits {
			return s.internal.BuildWithUnits(ctx, req.Key)
		}
		return s.internal.Build(ctx, req.Key)
	})
}

// UpdateTask creates, moves, or changes the arc's task with the compile from
// PrepareUpdateTask. Unbind deletes the arc's task; unbinding a running arc is
// rejected.
func (s *Service) UpdateTask(
	ctx context.Context,
	tx gorp.Tx,
	req UpdateTaskRequest,
	b arc.Build,
) (UpdateTaskResponse, error) {
	tsk, err := s.internal.NewWriter(tx).UpdateTask(ctx, req.Key, req.update(b))
	if err != nil {
		return UpdateTaskResponse{}, err
	}
	return UpdateTaskResponse{Task: tsk}, nil
}

func (r UpdateTaskRequest) update(b arc.Build) arc.TaskUpdate {
	return arc.TaskUpdate{
		Rack:        r.Rack,
		Unbind:      r.Unbind,
		Performance: r.Performance,
		AutoStart:   r.AutoStart,
		Build:       b,
	}
}

var _ bind.Named = RetrieveRequest{}

// Named implements bind.Named. It returns the Arcs that the top level of Where selects
// by key.
func (r RetrieveRequest) Named() []resource.ID {
	if r.Where == nil {
		return nil
	}
	return bind.Keys(r.Where.Key, arc.ResourceID)
}

// Retrieve returns the Arcs that req selects and that the subject can retrieve.
func (s *Service) Retrieve(
	ctx context.Context,
	snap bind.Snapshot,
	req RetrieveRequest,
) (RetrieveResponse, error) {
	res := RetrieveResponse{Seq: snap.Seq()}
	q, err := ApplyRetrieve(req, s.internal.NewRetrieve().Entries(&res.Arcs))
	if err != nil {
		return RetrieveResponse{}, err
	}
	if err = q.Where(bind.Filter(snap, arc.Match)).Exec(ctx, snap); err != nil {
		return RetrieveResponse{}, err
	}
	// Raw is derived from the replicated document and not stored, so materialize it
	// before compilation and for clients that read the source text directly rather than
	// reconstructing the document.
	for i := range res.Arcs {
		res.Arcs[i] = materialize(res.Arcs[i])
	}
	if req.IncludeStatus {
		if err = s.includeStatus(ctx, snap, res.Arcs); err != nil {
			return RetrieveResponse{}, err
		}
	}
	if req.IncludeChanges {
		if err = s.includeChanges(ctx, snap, res.Arcs); err != nil {
			return RetrieveResponse{}, err
		}
	}
	return res, nil
}

// Compiled returns a handler that runs retrieve and then, when the request includes
// programs, compiles each automation that retrieve returns. Compilation runs after
// retrieve releases its snapshot. A rack's request is its Driver taking the programs to
// run, so it records each program's channels for the task that the rack holds.
func (s *Service) Compiled(
	retrieve freighter.UnaryHandler[RetrieveRequest, RetrieveResponse],
) freighter.UnaryHandler[RetrieveRequest, RetrieveResponse] {
	return func(ctx context.Context, req RetrieveRequest) (RetrieveResponse, error) {
		res, err := retrieve(ctx, req)
		if err != nil || !req.IncludeProgram {
			return res, err
		}
		for i := range res.Arcs {
			if err = s.compile(ctx, &res.Arcs[i]); err != nil {
				return RetrieveResponse{}, err
			}
		}
		return res, nil
	}
}

// includeChanges attaches to each automation what changed since its task was
// deployed. An automation that was never deployed and a module get none.
func (s *Service) includeChanges(
	ctx context.Context,
	snap gorp.Snapshot,
	arcs []Arc,
) error {
	keys := make([]arc.Key, len(arcs))
	for i, a := range arcs {
		keys[i] = a.Base().Key
	}
	records, err := s.internal.RetrieveDrift(ctx, snap, keys...)
	if err != nil {
		return err
	}
	for i, a := range arcs {
		automation, ok := a.Variant.(arc.AutomationArc)
		if !ok {
			continue
		}
		if rec, ok := records[automation.Key]; ok {
			automation.Changes = arc.Changes(rec)
		}
		arcs[i].Variant = automation
	}
	return nil
}

// includeStatus attaches each module's compile status. An automation has none.
func (s *Service) includeStatus(
	ctx context.Context,
	snap gorp.Snapshot,
	arcs []Arc,
) error {
	ids := make([]resource.ID, len(arcs))
	for i, a := range arcs {
		ids[i] = a.ResourceID()
	}
	statuses, err := s.status.Join[struct{}](ctx, snap, ids)
	if err != nil {
		return err
	}
	for i, st := range statuses {
		if module, ok := arcs[i].Variant.(arc.ModuleArc); ok {
			module.Status = st
			arcs[i].Variant = module
		}
	}
	return nil
}

// LSPMessage represents a single JSON-RPC message for the LSP.
type LSPMessage = arctransport.JSONRPCMessage

// LSP serves the Arc language server over stream. The server treats the channels and
// modules that the subject of the stream cannot retrieve as unknown names, and renames
// channels through the channel dispatch route as the subject.
func (s *Service) LSP(
	ctx context.Context,
	stream freighter.ServerStream[LSPMessage, LSPMessage],
) error {
	md := freighter.MDFromContext(ctx)
	subject := auth.GetSubject(ctx)
	lsp, err := s.internal.NewLSP(arc.LSPConfig{
		Allowed: func(ctx context.Context) (allowed func(resource.ID) bool, err error) {
			err = s.db.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
				allowed, err = s.rbac.NewEnforcer(snap).
					Allowed(ctx, subject, access.ActionRetrieve)
				return err
			})
			if err != nil {
				return nil, err
			}
			return allowed, nil
		},
		Rename: func(ctx context.Context, key channel.Key, name string) error {
			// The LSP renames with a context of its own, which holds no request
			// metadata.
			req := md
			req.Context = ctx
			_, err := s.dispatchChannel(req, apichannel.DispatchRequest{
				Key: key,
				Actions: []channel.Action{
					channel.NewRenameAction(channel.RenamePayload{Name: name}),
				},
			})
			return err
		},
	})
	if err != nil {
		return err
	}
	return arctransport.ServeFreighter(ctx, arctransport.Config{
		Server: lsp,
		Stream: stream,
	})
}

// materialize returns a with the raw text of a text-mode Arc derived from its document.
func materialize(a Arc) Arc {
	b := a.Base()
	src, ok := b.Source.Variant.(arc.TextSource)
	if !ok {
		return a
	}
	src.Text = src.Text.Materialize()
	b.Source.Variant = src
	a.SetBase(b)
	return a
}

// compile compiles the source of an automation into its program, and leaves a module
// as is. A rack's compile records the program's channels for the rack's task. Returns
// an error if parsing, analysis, or compilation fails.
func (s *Service) compile(ctx context.Context, a *Arc) error {
	automation, ok := a.Variant.(arc.AutomationArc)
	if !ok {
		return nil
	}
	compiled, err := s.compiled(ctx, automation)
	if err != nil {
		return err
	}
	automation.Program = compiled.Program
	automation.ProgramUnits = compiled.ProgramUnits
	a.Variant = automation
	return nil
}

// compiled returns automation with its program, by the one rule that every caller
// takes. A rack's fetch is its Driver taking the program to run, which records the
// program's channels for the task that the rack holds. A failure that holds diagnostics
// returns as a CompileError with its whole text: the diagnostics of each module that
// fails, named by its path, then those of the automation.
func (s *Service) compiled(
	ctx context.Context,
	automation arc.AutomationArc,
) (arc.AutomationArc, error) {
	var (
		compiled arc.AutomationArc
		err      error
	)
	if subject := auth.GetSubject(ctx); subject.Type == resource.TypeRack {
		var driver rack.Key
		if driver, err = rack.KeyFromResourceID(subject); err != nil {
			return arc.AutomationArc{}, err
		}
		compiled, err = s.internal.DeployProgram(ctx, automation.Key, driver)
	} else {
		compiled, err = s.internal.CompileProgram(ctx, automation.Key)
	}
	if _, ok := errors.AsType[*diagnostics.Diagnostics](err); ok {
		return arc.AutomationArc{}, CompileError{Diagnostics: err.Error()}
	}
	if err != nil {
		return arc.AutomationArc{}, err
	}
	return compiled, nil
}

// CalculationsRequest selects the calculated channels that a program reads.
type CalculationsRequest struct {
	// Channels are the keys of the channels that the program reads.
	Channels channel.Keys `json:"channels" msgpack:"channels"`
}

var _ bind.Named = CalculationsRequest{}

// Named implements bind.Named. The subject needs retrieve on each channel.
func (r CalculationsRequest) Named() []resource.ID {
	return lo.Map(r.Channels, func(k channel.Key, _ int) resource.ID {
		return channel.ResourceID(k)
	})
}

// CalculationsResponse holds the calculated channels that a program reads, compiled.
type CalculationsResponse struct {
	// Calculations are the calculated channels that the program reads, nested ones
	// included, dependencies first.
	Calculations []arc.Calculation `json:"calculations" msgpack:"calculations"`
	// Channels are the keys of every channel that the Core read to compile the
	// calculations, including the ones that it left out. A change to any of them can
	// change the calculations.
	Channels channel.Keys `json:"channels" msgpack:"channels"`
	// Omitted are the requested channels whose calculation the Core left out, as its
	// expression, or one that it reads, does not compile. A channel created or renamed
	// to a name that such an expression uses can bring it back. Channels does not
	// include a name that resolves to no channel.
	Omitted channel.Keys `json:"omitted" msgpack:"omitted"`
}

// CheckCalculations returns nothing. Bound with bind.Read, it checks that the subject
// can retrieve each channel that a CalculationsRequest names.
func (s *Service) CheckCalculations(
	context.Context,
	bind.Snapshot,
	CalculationsRequest,
) (struct{}, error) {
	return struct{}{}, nil
}

// Calculations returns a handler that compiles the calculated channels that a program
// reading req.Channels needs. A requested channel that does not exist is left out.
// check runs on the requested channels before the compile, and on every channel in the
// response after it, so the subject needs retrieve on each. A denial after the compile
// names no channel, so that it does not show a channel the request did not name. The
// compile runs outside the snapshot of check.
func (s *Service) Calculations(
	check freighter.UnaryHandler[CalculationsRequest, struct{}],
) freighter.UnaryHandler[CalculationsRequest, CalculationsResponse] {
	return func(ctx context.Context, req CalculationsRequest) (CalculationsResponse, error) {
		if _, err := check(ctx, req); err != nil {
			return CalculationsResponse{}, err
		}
		reads := set.New(req.Channels...)
		res, err := resolver.RetryChanged(ctx, func() (CalculationsResponse, error) {
			return s.compileCalculations(ctx, reads)
		})
		if err != nil {
			return CalculationsResponse{}, err
		}
		if _, err = check(
			ctx,
			CalculationsRequest{Channels: res.Channels},
		); errors.Is(err, access.ErrDenied) {
			return CalculationsResponse{}, errors.Wrap(
				access.ErrDenied,
				"cannot retrieve a channel that the calculations read",
			)
		} else if err != nil {
			return CalculationsResponse{}, err
		}
		return res, nil
	}
}

// readCalculated returns the channels of keys that exist, and the calculation of each
// one that has one, as one snapshot holds them.
func (s *Service) readCalculated(
	ctx context.Context,
	keys channel.Keys,
) (
	channels []channel.Channel,
	calcs map[channel.Key]calculation.Calculation,
	err error,
) {
	err = s.db.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		if err := s.channel.NewRetrieve().
			Entries(&channels).
			Where(channel.MatchKeys(keys...)).
			SkipMissingKeys().
			Exec(ctx, snap); err != nil {
			return err
		}
		var err error
		calcs, err = s.calculation.Outputs(ctx, snap, keys...)
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	return channels, calcs, nil
}

// compileCalculations compiles the calculated channels in reads and the ones they read
// in turn, dependencies first. It leaves out a channel whose expression fails analysis
// or that reads itself through other channels, and each channel that reads it. The
// Core cannot compute such a channel either. A key in reads with no channel is left
// out.
func (s *Service) compileCalculations(
	ctx context.Context,
	reads set.Set[channel.Key],
) (CalculationsResponse, error) {
	res := CalculationsResponse{
		Calculations: []arc.Calculation{},
		Channels:     channel.Keys{},
		Omitted:      channel.Keys{},
	}
	if len(reads) == 0 {
		return res, nil
	}
	channels, calcs, err := s.readCalculated(ctx, reads.Slice())
	if err != nil {
		return CalculationsResponse{}, err
	}
	g, err := graph.New(graph.Config{
		Instrumentation: s.Instrumentation,
		Channel:         s.channel,
		Calculation:     s.calculation,
		DB:              s.db,
	})
	if err != nil {
		return CalculationsResponse{}, err
	}
	for _, ch := range channels {
		c, ok := calcs[ch.Key()]
		if !ok {
			continue
		}
		err = g.Add(ctx, ch, c)
		_, invalid := errors.AsType[*diagnostics.Diagnostics](err)
		if err != nil && !invalid && !errors.Is(err, graph.ErrCycle) {
			return CalculationsResponse{}, err
		}
		if err != nil {
			res.Omitted = append(res.Omitted, ch.Key())
		}
	}
	res.Channels = append(res.Channels, g.TakeExamined().Slice()...)
	cumulative, err := s.calculation.Cumulative(
		ctx,
		s.db,
		g.CalculatedKeys().Slice(),
	)
	if err != nil {
		return CalculationsResponse{}, err
	}
	for _, m := range g.CalculateFlat() {
		res.Calculations = append(res.Calculations, arc.Calculation{
			Channel:      m.Channel.Key(),
			Primary:      m.Primary,
			Cumulative:   cumulative.Contains(m.Channel.Key()),
			Program:      m.Program,
			ProgramUnits: unitUses(m.Dependencies.Units),
		})
	}
	slices.Sort(res.Channels)
	slices.Sort(res.Omitted)
	return res, nil
}

// unitUses returns units, the key of a unit by channel, as a list in the order of its
// channels.
func unitUses(units map[channel.Key]uint16) []channel.UnitUse {
	uses := make([]channel.UnitUse, 0, len(units))
	for _, key := range slices.Sorted(maps.Keys(units)) {
		uses = append(uses, channel.UnitUse{
			Channel: key,
			Unit:    channel.UnitKey(units[key]),
		})
	}
	return uses
}
