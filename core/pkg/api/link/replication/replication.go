// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package replication exposes to clients the rules that say what the linked Cores get a
// copy of.
package replication

import (
	"context"
	"slices"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/policy"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for the replication API service.
type ServiceConfig struct {
	// Replication stores the rules and the destinations.
	//
	// [REQUIRED]
	Replication *replication.Service
	// Runtime makes the copies.
	//
	// [REQUIRED]
	Runtime *runtime.Runtime
	// Link holds the links to the other Cores.
	//
	// [REQUIRED]
	Link *link.Service
	// ClusterKey is the cluster key of this Core.
	//
	// [REQUIRED]
	ClusterKey uuid.UUID
	// Status tells which Core each link leads to.
	//
	// [REQUIRED]
	Status *status.Service
	// DB holds the policies that the access checks read.
	//
	// [REQUIRED]
	DB *gorp.DB
	// RBAC checks that a subject can retrieve the samples that a rule copies.
	//
	// [REQUIRED]
	RBAC *rbac.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Replication = override.Nil(c.Replication, other.Replication)
	c.Runtime = override.Nil(c.Runtime, other.Runtime)
	c.Link = override.Nil(c.Link, other.Link)
	c.ClusterKey = override.UUID(c.ClusterKey, other.ClusterKey)
	c.Status = override.Nil(c.Status, other.Status)
	c.DB = override.Nil(c.DB, other.DB)
	c.RBAC = override.Nil(c.RBAC, other.RBAC)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("replication", c.Replication)
	v.NotNil("runtime", c.Runtime)
	v.NotNil("link", c.Link)
	v.Ternary("cluster_key", c.ClusterKey == uuid.Nil(), "must be set")
	v.NotNil("status", c.Status)
	v.NotNil("db", c.DB)
	v.NotNil("rbac", c.RBAC)
	return v.Error()
}

// Service serves the replication rules, and what holds for each other Core as a whole.
type Service struct{ cfg ServiceConfig }

// NewService returns a Service with the given configuration.
func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{cfg: cfg}, nil
}

// MirrorTables returns the names of the tables that the writes of rules and policies
// keep, for bind.ServiceConfig.Mirrors.
func MirrorTables() []string {
	return slices.Concat(replication.MirrorTables(), policy.MirrorTables())
}

// TakeRequest is what a Core sends to a linked one, which makes the copies.
type TakeRequest = policy.TakeRequest

// TakeResponse is a response to a TakeRequest.
type TakeResponse = policy.TakeResponse

// Take does the orders of req, which another Core sends for its replication policies.
// The link of that Core is the one whose user the subject is, so no Core can speak for
// another one. Take refuses each order that makes or changes a rule unless the subject
// has create and update on replication rules, and retrieve on the samples that the rule
// copies. A Core needs no right to end its own copies, also when another of its rules
// then copies more of the samples. Take returns a validation error when the orders are
// for another Core, or when no link has the user.
func (s *Service) Take(
	ctx context.Context,
	req TakeRequest,
) (TakeResponse, error) {
	if req.Core != s.cfg.ClusterKey {
		return TakeResponse{}, validate.PathedError(
			errors.Wrap(validate.ErrValidation, "the orders are for another Core"),
			"core",
		)
	}
	var res TakeResponse
	err := s.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		key, err := s.linkOf(ctx, tx, auth.GetSubject(ctx))
		if err != nil {
			return err
		}
		res.Answers, err = s.cfg.Replication.NewWriter(tx).
			Take(ctx, replication.Orders{
				Link:   key,
				Orders: req.Orders,
				Allow: func(r replication.Rule) (bool, error) {
					err := s.enforceTaken(ctx, tx, r)
					if errors.Is(err, access.ErrDenied) {
						return false, nil
					}
					return err == nil, err
				},
			})
		return err
	})
	if err != nil {
		return TakeResponse{}, err
	}
	return res, nil
}

// linkOf returns the key of the link whose user is subject. It returns a validation
// error when no link has that user. At most one can.
func (s *Service) linkOf(
	ctx context.Context,
	snap gorp.Snapshot,
	subject access.Subject,
) (link.Key, error) {
	refuse := func(reason string) (link.Key, error) {
		return link.Key{}, errors.Wrap(validate.ErrValidation, reason)
	}
	if subject.ID().Type != resource.TypeUser {
		return refuse("only the user of a link can send the policies of its Core")
	}
	key, err := user.KeyFromResourceID(subject.ID())
	if err != nil {
		return link.Key{}, err
	}
	var l link.Link
	if err = s.cfg.Link.NewRetrieve().
		Where(link.MatchUsers(key)).
		Entry(&l).
		Exec(ctx, snap); errors.Is(err, query.ErrNotFound) {
		return refuse("no link here names the user of this call, so this Core cannot " +
			"tell where its copies go")
	}
	return l.Key, err
}

// enforceTaken returns an error that wraps access.ErrDenied when the subject of ctx
// cannot make or change a rule as r.
func (s *Service) enforceTaken(
	ctx context.Context,
	snap gorp.Snapshot,
	r replication.Rule,
) error {
	for _, action := range []access.Action{access.ActionCreate, access.ActionUpdate} {
		if err := s.cfg.RBAC.NewEnforcer(snap).Enforce(ctx, access.Request{
			Subject: auth.GetSubject(ctx),
			Action:  action,
			Objects: []resource.ID{{Type: resource.TypeReplicationRule}},
		}); err != nil {
			return err
		}
	}
	return s.enforceRead(ctx, snap, r)
}

// enforceRead returns an error that wraps access.ErrDenied when the subject of ctx
// cannot retrieve the samples that one of rules copies: those of each channel that it
// names alone, or those of every channel otherwise, since any channel can join later. A
// rule that has lost its last target copies none, so it needs no right.
func (s *Service) enforceRead(
	ctx context.Context,
	snap gorp.Snapshot,
	rules ...replication.Rule,
) error {
	return s.cfg.RBAC.NewEnforcer(snap).Enforce(ctx, access.Request{
		Subject: auth.GetSubject(ctx),
		Action:  access.ActionRetrieve,
		Objects: lo.FlatMap(rules, func(r replication.Rule, _ int) []resource.ID {
			isChannel := func(id resource.ID) bool {
				return id.Type == resource.TypeChannel
			}
			if r.Everything || !lo.EveryBy(r.Targets, isChannel) {
				return []resource.ID{{Type: resource.TypeFramer}}
			}
			return lo.Map(r.Targets, func(id resource.ID, _ int) resource.ID {
				return resource.ID{Type: resource.TypeFramer, Key: id.Key}
			})
		}),
	})
}

// PreviewRequest is a request to preview a replication rule.
type PreviewRequest struct {
	// Rule is the rule to preview, which need not be saved. It takes the place of the
	// stored rule of its policy.
	Rule replication.Rule `json:"rule"`
}

// PreviewResponse says what a replication rule would change and copy.
type PreviewResponse = replication.Preview

// Preview returns what the rule of req would change and copy. It changes nothing. The
// subject needs retrieve on the link of the rule and on the samples that the rule
// copies.
func (s *Service) Preview(
	ctx context.Context,
	req PreviewRequest,
) (PreviewResponse, error) {
	if err := s.enforcePreview(ctx, req.Rule); err != nil {
		return PreviewResponse{}, err
	}
	return s.cfg.Runtime.Preview(ctx, req.Rule)
}

// enforcePreview returns an error that wraps access.ErrDenied when the subject of ctx
// cannot retrieve the link of r or the samples that r copies.
func (s *Service) enforcePreview(ctx context.Context, r replication.Rule) error {
	return s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		if err := s.cfg.RBAC.NewEnforcer(snap).Enforce(ctx, access.Request{
			Subject: auth.GetSubject(ctx),
			Action:  access.ActionRetrieve,
			Objects: []resource.ID{link.ResourceID(r.Link)},
		}); err != nil {
			return err
		}
		return s.enforceRead(ctx, snap, r)
	})
}

// PreviewProjectsRequest is a request for where the copies of a rule would go.
type PreviewProjectsRequest struct {
	// Rule is the rule to preview, as in PreviewRequest.
	Rule replication.Rule `json:"rule"`
	// Projects take the place of the projects that a person picked for the link. Absent
	// for the picked ones.
	Projects []replication.ProjectPair `json:"projects,omitzero"`
}

// PreviewProjectsResponse is a response to a PreviewProjectsRequest.
type PreviewProjectsResponse struct {
	// Projects holds one entry for each project of this Core with a channel that the
	// rule copies.
	Projects []replication.ProjectPreview `json:"projects"`
}

// PreviewProjects returns where on the other Core the copies of the rule of req would
// go. It reads that Core as the user of the link, and changes nothing. The subject
// needs the rights of Preview.
func (s *Service) PreviewProjects(
	ctx context.Context,
	req PreviewProjectsRequest,
) (PreviewProjectsResponse, error) {
	if err := s.enforcePreview(ctx, req.Rule); err != nil {
		return PreviewProjectsResponse{}, err
	}
	projects, err := s.cfg.Runtime.PreviewProjects(ctx, req.Rule, req.Projects)
	return PreviewProjectsResponse{Projects: projects}, err
}

// PreviewPathsRequest is a request for the paths of the channels that a rule copies.
type PreviewPathsRequest struct {
	// Rule is the rule to preview, as in PreviewRequest.
	Rule replication.Rule `json:"rule"`
	// Projects are the projects of this Core to answer for. Null is the Global tier.
	Projects []*project.Key `json:"projects"`
}

// PreviewPathsResponse is a response to a PreviewPathsRequest.
type PreviewPathsResponse struct {
	// Projects holds one entry for each project of the request, in the same order.
	Projects []replication.ProjectPaths `json:"projects"`
}

// PreviewPaths returns the path of each channel of the projects of req that its rule
// copies. It asks the other Core nothing, and changes nothing. The subject needs the
// rights of Preview.
func (s *Service) PreviewPaths(
	ctx context.Context,
	req PreviewPathsRequest,
) (res PreviewPathsResponse, err error) {
	if err = s.enforcePreview(ctx, req.Rule); err != nil {
		return PreviewPathsResponse{}, err
	}
	err = s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
		res.Projects, err = s.cfg.Replication.PreviewPaths(
			ctx, snap, req.Rule, req.Projects,
		)
		return err
	})
	return res, err
}

var _ bind.Named = RetrieveRequest{}

// Named implements bind.Named. It returns the rules that the top level of Where selects
// by key.
func (r RetrieveRequest) Named() []resource.ID {
	if r.Where == nil {
		return nil
	}
	return bind.Keys(r.Where.Key, replication.ResourceID)
}

// Retrieve returns the rules that req selects and that the subject can retrieve.
func (s *Service) Retrieve(
	ctx context.Context,
	snap bind.Snapshot,
	req RetrieveRequest,
) (RetrieveResponse, error) {
	res := RetrieveResponse{Seq: snap.Seq()}
	q, err := ApplyRetrieve(req, s.cfg.Replication.NewRetrieve().Entries(&res.Rules))
	if err != nil {
		return RetrieveResponse{}, err
	}
	if err = q.Where(bind.Filter(snap, replication.Match)).Exec(ctx, snap); err != nil {
		return RetrieveResponse{}, err
	}
	return res, nil
}

// AppliedRequest is a request for what the rules of each link do with channels.
type AppliedRequest struct {
	// Keys are the keys of the channels.
	Keys channel.Keys `json:"keys"`
}

var _ bind.Named = AppliedRequest{}

// Named implements bind.Named.
func (r AppliedRequest) Named() []resource.ID {
	return channel.ResourceIDsFromKeys(r.Keys)
}

// AppliedResponse is a response to an AppliedRequest.
type AppliedResponse struct {
	// Applied holds one entry for each channel and link.
	Applied []replication.Applied `json:"applied"`
}

// Applied returns what the rules of each link do with the channels of req. It leaves
// out the links and the rules that the subject cannot retrieve. It returns an error
// that wraps query.ErrNotFound when a channel does not exist.
func (s *Service) Applied(
	ctx context.Context,
	snap bind.Snapshot,
	req AppliedRequest,
) (AppliedResponse, error) {
	links, err := s.links(ctx, snap)
	if err != nil {
		return AppliedResponse{}, err
	}
	applied, err := s.cfg.Replication.Applied(ctx, snap, links, req.Keys...)
	if err != nil {
		return AppliedResponse{}, err
	}
	return AppliedResponse{
		Applied: lo.Filter(applied, func(a replication.Applied, _ int) bool {
			switch o := a.Outcome.Variant.(type) {
			case replication.CopiedOutcome:
				return snap.Allowed(replication.ResourceID(o.Rule))
			case replication.LeftOutOutcome:
				return snap.Allowed(replication.ResourceID(o.Rule))
			default:
				return true
			}
		}),
	}, nil
}

// links returns the keys of the links that the subject of snap can retrieve.
func (s *Service) links(ctx context.Context, snap bind.Snapshot) ([]link.Key, error) {
	var links []link.Link
	if err := s.cfg.Link.NewRetrieve().
		Where(bind.Filter(snap, link.Match)).
		Entries(&links).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	return lo.Map(links, func(l link.Link, _ int) link.Key { return l.Key }), nil
}

// DeleteRequest is a request to delete replication rules.
type DeleteRequest struct {
	// Keys are the keys of the rules to delete.
	Keys []replication.Key `json:"keys"`
}

// Delete deletes the rules with the given keys. A key that matches no rule is ignored.
// A wider rule can then copy more of the samples, so the subject must be able to
// retrieve the samples of the deleted ones, as for Preview.
func (s *Service) Delete(
	ctx context.Context,
	tx gorp.Tx,
	req DeleteRequest,
) (struct{}, error) {
	var rules []replication.Rule
	if err := s.cfg.Replication.NewRetrieve().
		Where(replication.MatchKeys(req.Keys...)).
		Entries(&rules).
		SkipMissingKeys().
		Exec(ctx, tx); err != nil {
		return struct{}{}, err
	}
	if err := s.enforceRead(ctx, tx, rules...); err != nil {
		return struct{}{}, err
	}
	return struct{}{}, s.cfg.Replication.NewWriter(tx).Delete(ctx, req.Keys...)
}

// RetrieveDestinationsRequest is a request for what holds for other Cores as a whole.
type RetrieveDestinationsRequest struct {
	// Links are the links to those Cores. Absent for every link.
	Links []link.Key `json:"links,omitzero"`
	// Cluster is the cluster key of the Core that the links lead to, as of their last
	// contact. Absent for links to any Core.
	Cluster *uuid.UUID `json:"cluster,omitzero"`
}

var _ bind.Named = RetrieveDestinationsRequest{}

// Named implements bind.Named.
func (r RetrieveDestinationsRequest) Named() []resource.ID {
	return lo.Map(
		r.Links, func(k link.Key, _ int) resource.ID { return link.ResourceID(k) },
	)
}

// RetrieveDestinationsResponse is a response to a RetrieveDestinationsRequest.
type RetrieveDestinationsResponse struct {
	// Destinations holds one entry for each link, with the defaults for a link with
	// nothing set.
	Destinations []replication.Destination `json:"destinations"`
}

// RetrieveDestinations returns what holds for the copies over each link that req
// selects. It leaves out what the subject cannot retrieve.
func (s *Service) RetrieveDestinations(
	ctx context.Context,
	snap bind.Snapshot,
	req RetrieveDestinationsRequest,
) (RetrieveDestinationsResponse, error) {
	keys, err := s.links(ctx, snap)
	if err != nil {
		return RetrieveDestinationsResponse{}, err
	}
	if req.Links != nil {
		keys = lo.Intersect(req.Links, keys)
	}
	if req.Cluster != nil {
		if keys, err = s.leadingTo(ctx, snap, *req.Cluster, keys); err != nil {
			return RetrieveDestinationsResponse{}, err
		}
	}
	var res RetrieveDestinationsResponse
	for _, key := range keys {
		if !snap.Allowed(replication.DestinationID(key)) {
			continue
		}
		d, err := s.cfg.Replication.Destination(ctx, snap, key)
		if err != nil {
			return RetrieveDestinationsResponse{}, err
		}
		res.Destinations = append(res.Destinations, d)
	}
	return res, nil
}

// leadingTo returns those of the links with keys that led to the Core with the given
// cluster key at their last contact.
func (s *Service) leadingTo(
	ctx context.Context,
	snap gorp.Snapshot,
	cluster uuid.UUID,
	keys []link.Key,
) ([]link.Key, error) {
	statuses, err := s.cfg.Status.Join[link.StatusDetails](ctx, snap, lo.Map(
		keys, func(k link.Key, _ int) resource.ID { return link.ResourceID(k) },
	))
	if err != nil {
		return nil, err
	}
	return lo.Filter(keys, func(_ link.Key, i int) bool {
		st := statuses[i]
		return st != nil && lo.FromPtr(st.Details.Cluster) == cluster
	}), nil
}

// SetDestinationRequest is a request to set what holds for another Core as a whole.
type SetDestinationRequest struct {
	// Destination takes the place of what its link has.
	Destination replication.Destination `json:"destination"`
}

// SetDestination stores the destination of req. An earlier start copies more samples,
// so the subject needs retrieve on those that the rules of the link copy.
// It returns a validation error when its link does not exist, or when two of its
// entries hold the same project.
func (s *Service) SetDestination(
	ctx context.Context,
	tx gorp.Tx,
	req SetDestinationRequest,
) (struct{}, error) {
	var rules []replication.Rule
	if err := s.cfg.Replication.NewRetrieve().
		Where(replication.MatchLinks(req.Destination.Link)).
		Entries(&rules).
		Exec(ctx, tx); err != nil {
		return struct{}{}, err
	}
	if err := s.enforceRead(ctx, tx, rules...); err != nil {
		return struct{}{}, err
	}
	return struct{}{}, s.cfg.Replication.NewWriter(tx).
		SetDestination(ctx, req.Destination)
}

// enforceDestination returns an error that wraps access.ErrDenied when the subject of
// ctx cannot update what holds for the copies over the link with the given key.
func (s *Service) enforceDestination(ctx context.Context, key link.Key) error {
	return s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		return s.cfg.RBAC.NewEnforcer(snap).Enforce(ctx, access.Request{
			Subject: auth.GetSubject(ctx),
			Action:  access.ActionUpdate,
			Objects: []resource.ID{replication.DestinationID(key)},
		})
	})
}

// CopyAgainRequest is a request to copy everything to another Core again.
type CopyAgainRequest struct {
	// Link is the link to that Core.
	Link link.Key `json:"link"`
}

// CopyAgain makes the old data on the Core at the other end of the link what the rules
// say now, for all that this Core still has, also what a person deleted there. What
// only the other Core still has stays. The subject needs update on the destination of
// the link. CopyAgain returns an error that wraps link.ErrDown when only the other Core
// can tell which Core it is, and the link is down.
func (s *Service) CopyAgain(
	ctx context.Context,
	req CopyAgainRequest,
) (struct{}, error) {
	if err := s.enforceDestination(ctx, req.Link); err != nil {
		return struct{}{}, err
	}
	return struct{}{}, s.cfg.Runtime.CopyAgain(ctx, req.Link)
}

// ReadBackRequest is a request to bring back samples from their copies.
type ReadBackRequest struct {
	// Link is the link to the Core that holds the copies.
	Link link.Key `json:"link"`
	// TimeRange holds the samples to bring back. Absent for all time.
	TimeRange *telem.TimeRange `json:"time_range,omitzero"`
	// Incomplete also brings back copies that did not always get every sample.
	Incomplete bool `json:"incomplete"`
}

// ReadBack brings back the samples that the Core at the other end of the link holds and
// this Core does not. It returns once the read-back is stored: the status of the link's
// replication shows its end. The subject needs update on the destination of the link.
// ReadBack returns the errors of runtime.Runtime.ReadBack.
func (s *Service) ReadBack(
	ctx context.Context,
	req ReadBackRequest,
) (struct{}, error) {
	if err := s.enforceDestination(ctx, req.Link); err != nil {
		return struct{}{}, err
	}
	return struct{}{}, s.cfg.Runtime.ReadBack(
		ctx, req.Link, req.TimeRange, req.Incomplete,
	)
}

// StopReadBackRequest is a request to end a read-back.
type StopReadBackRequest struct {
	// Link is the link to the Core that holds the copies.
	Link link.Key `json:"link"`
}

// StopReadBack ends the read-back over the link, if any, and forgets what the last one
// missed. The samples that came back stay. The subject needs update on the destination
// of the link.
func (s *Service) StopReadBack(
	ctx context.Context,
	req StopReadBackRequest,
) (struct{}, error) {
	if err := s.enforceDestination(ctx, req.Link); err != nil {
		return struct{}{}, err
	}
	s.cfg.Runtime.StopReadBack(ctx, req.Link)
	return struct{}{}, nil
}
