// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package link serves the link routes.
package link

import (
	"context"
	"net/http"
	"strings"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for the link API service.
type ServiceConfig struct {
	// Link stores and retrieves links.
	//
	// [REQUIRED]
	Link *link.Service
	// DB is the database the policies are read from.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Access decides who may use a link.
	//
	// [REQUIRED]
	Access *rbac.Service
	// Status retrieves link statuses.
	//
	// [REQUIRED]
	Status *status.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Link = override.Nil(c.Link, other.Link)
	c.DB = override.Nil(c.DB, other.DB)
	c.Access = override.Nil(c.Access, other.Access)
	c.Status = override.Nil(c.Status, other.Status)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("link", c.Link)
	v.NotNil("db", c.DB)
	v.NotNil("access", c.Access)
	v.NotNil("status", c.Status)
	return v.Error()
}

// Service serves the link routes.
type Service struct {
	cfg ServiceConfig
}

// NewService returns a Service. It returns a validation error when the configuration
// is invalid.
func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{cfg: cfg}, nil
}

type (
	// CreateRequest carries the links to create.
	CreateRequest struct {
		// Links are the links to store. A nil key mints a new one.
		Links []link.Link `json:"links" msgpack:"links"`
	}
	// CreateResponse carries the created links with their keys.
	CreateResponse struct {
		// Links are the stored links, without their statuses.
		Links []link.Link `json:"links" msgpack:"links"`
	}
)

var _ bind.Returns = CreateResponse{}

// Returned implements bind.Returns.
func (r CreateResponse) Returned() []resource.ID {
	return lo.Map(r.Links, func(l link.Link, _ int) resource.ID {
		return link.ResourceID(l.Key)
	})
}

// Replay reads back the links of a create that carried an idempotency key.
func (s *Service) Replay() bind.Replay[CreateResponse, link.Key] {
	return bind.Replay[CreateResponse, link.Key]{
		Index: s.cfg.Link.Idempotency(),
		Keys: func(res CreateResponse) []link.Key {
			return lo.Map(
				res.Links,
				func(l link.Link, _ int) link.Key { return l.Key },
			)
		},
		Retrieve: func(
			ctx context.Context,
			tx gorp.Tx,
			rec gorp.IdempotencyRecord[link.Key],
		) (CreateResponse, error) {
			var res CreateResponse
			if err := s.cfg.Link.NewRetrieve().
				Where(link.MatchKeys(rec.Keys...)).
				Entries(&res.Links).
				Exec(ctx, tx); err != nil {
				return CreateResponse{}, err
			}
			for i := range res.Links {
				res.Links[i].Status = nil
			}
			return res, nil
		},
	}
}

// Create stores the given links.
func (s *Service) Create(
	ctx context.Context,
	tx gorp.Tx,
	req CreateRequest,
) (CreateResponse, error) {
	w := s.cfg.Link.NewWriter(tx)
	for i := range req.Links {
		req.Links[i].Status = nil
		if err := w.Create(ctx, &req.Links[i]); err != nil {
			return CreateResponse{}, err
		}
	}
	return CreateResponse(req), nil
}

// DispatchRequest carries an action sequence to apply to one link.
type DispatchRequest = actions.DispatchRequest[link.Key, link.Action]

// Dispatch applies the action sequence to the link atomically. Subscribers to
// sy_core_link_action_set receive the sequence after the transaction commits.
func (s *Service) Dispatch(
	ctx context.Context,
	tx gorp.Tx,
	req DispatchRequest,
) (struct{}, error) {
	return struct{}{}, s.cfg.Link.NewWriter(tx).
		WithDispatchKey(req.DispatchKey).
		Apply(ctx, req.Key, req.Actions...)
}

// DeleteRequest carries the keys of the links to delete.
type DeleteRequest struct {
	// Keys selects the links to delete.
	Keys []link.Key `json:"keys" msgpack:"keys"`
}

// Delete removes the given links with their statuses.
func (s *Service) Delete(
	ctx context.Context,
	tx gorp.Tx,
	req DeleteRequest,
) (struct{}, error) {
	return struct{}{}, s.cfg.Link.NewWriter(tx).Delete(ctx, req.Keys...)
}

var _ bind.Named = RetrieveRequest{}

// Named implements bind.Named. It returns the links that the top level of Where
// selects by key.
func (r RetrieveRequest) Named() []resource.ID {
	if r.Where == nil {
		return nil
	}
	return bind.Keys(r.Where.Key, link.ResourceID)
}

// Retrieve returns the links that req selects and that the subject can retrieve.
func (s *Service) Retrieve(
	ctx context.Context,
	snap bind.Snapshot,
	req RetrieveRequest,
) (RetrieveResponse, error) {
	res := RetrieveResponse{Seq: snap.Seq()}
	q, err := ApplyRetrieve(
		req,
		s.cfg.Link.NewRetrieve().Entries(&res.Links),
	)
	if err != nil {
		return RetrieveResponse{}, err
	}
	if err := q.Where(bind.Filter(snap, link.Match)).
		Exec(ctx, snap); err != nil {
		return RetrieveResponse{}, err
	}
	if !req.IncludeStatus {
		return res, nil
	}
	ids := lo.Map(
		res.Links,
		func(l link.Link, _ int) resource.ID {
			return l.ResourceID()
		},
	)
	statuses, err := s.cfg.Status.Join[link.StatusDetails](ctx, snap, ids)
	if err != nil {
		return RetrieveResponse{}, err
	}
	for i, st := range statuses {
		res.Links[i].Status = st
	}
	return res, nil
}

type (
	// RetrieveTrafficRequest is a request for the traffic of each connected link.
	RetrieveTrafficRequest struct{}
	// RetrieveTrafficResponse is a response to a RetrieveTrafficRequest.
	RetrieveTrafficResponse struct {
		// Traffic has an entry for each link that is connected and that the subject can
		// retrieve.
		Traffic []link.Traffic `json:"traffic"`
	}
)

// RetrieveTraffic returns what goes over the connected links that the subject can
// retrieve.
func (s *Service) RetrieveTraffic(
	_ context.Context,
	snap bind.Snapshot,
	_ RetrieveTrafficRequest,
) (RetrieveTrafficResponse, error) {
	return RetrieveTrafficResponse{Traffic: lo.Filter(
		s.cfg.Link.Traffic(),
		func(t link.Traffic, _ int) bool {
			return snap.Allowed(link.ResourceID(t.Link))
		},
	)}, nil
}

// Connect takes the connection that another Core opens with r, and holds it until it
// ends. It returns a validation error when the caller is not a user, and the errors of
// link.Service.Accept.
func (s *Service) Connect(w http.ResponseWriter, r *http.Request) error {
	id, err := auth.ResolveUser(r.Context(), resource.ID{})
	if err != nil {
		return err
	}
	key, err := user.KeyFromResourceID(id)
	if err != nil {
		return err
	}
	return s.cfg.Link.Accept(w, r, key)
}

// Pass sends r to the other Core of a link and writes its answer to w. The pattern of
// the route must end in {key}/{path...}: the key of the link, and the path below the
// root of the API of the other Core. The caller needs retrieve on the link, and the
// other Core lets the call do no more than the caller may do here.
func (s *Service) Pass(w http.ResponseWriter, r *http.Request) error {
	key, err := uuid.Parse(r.PathValue("key"))
	if err != nil {
		return validate.PathedError(
			errors.Wrap(validate.ErrValidation, "must be the key of a link"), "key",
		)
	}
	ctx := r.Context()
	if err := s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		return s.cfg.Access.NewEnforcer(snap).Enforce(ctx, access.Request{
			Subject: auth.GetSubject(ctx),
			Action:  access.ActionRetrieve,
			Objects: []resource.ID{link.ResourceID(key)},
		})
	}); err != nil {
		return err
	}
	// PathValue holds the path decoded, which hides an escaped slash.
	route, _, _ := strings.Cut(r.Pattern, "{path...}")
	depth := strings.Count(route, "/")
	return s.cfg.Link.Pass(w, r, link.PassedCall{
		Link:    key,
		Path:    strings.SplitN(r.URL.EscapedPath(), "/", depth+1)[depth],
		Session: auth.GetSession(ctx),
	})
}
