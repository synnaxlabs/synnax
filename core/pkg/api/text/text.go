// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package text exposes text styles to clients of the Core API. Clients also retrieve
// the text styles that the Core ships through it.
package text

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/text"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// ShippedRecords returns the built-in text styles, which new documents use by default.
// The binder lets every subject retrieve and use them.
func ShippedRecords() []resource.ID {
	return lo.Map(text.Builtins(), func(s text.Style, _ int) resource.ID {
		return text.ResourceID(s.Key)
	})
}

// ServiceConfig is the configuration for the text style API service.
type ServiceConfig struct {
	// Text stores and retrieves text styles.
	//
	// [REQUIRED]
	Text *text.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Text = override.Nil(c.Text, other.Text)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("text", c.Text)
	return v.Error()
}

// Service is the API for text styles.
type Service struct{ internal *text.Service }

// NewService opens a Service with the given configuration.
func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{internal: cfg.Text}, nil
}

// CreateRequest holds the text styles to create.
type CreateRequest struct {
	// TextStyles are the text styles to create.
	TextStyles []text.Style `json:"text_styles"`
	// DispatchKey is stamped onto the create broadcasts so the sender skips its echo.
	DispatchKey string `json:"dispatch_key"`
	// RenameIfTaken gives a text style whose name is taken the first free number, such
	// as "Heading (1)". Without it, a taken name fails the create.
	RenameIfTaken bool `json:"rename_if_taken"`
}

// CreateResponse holds the created text styles.
type CreateResponse struct {
	// TextStyles are the created text styles, each with its key.
	TextStyles []text.Style `json:"text_styles"`
}

var _ bind.Returns = CreateResponse{}

// Returned implements bind.Returns.
func (r CreateResponse) Returned() []resource.ID {
	return lo.Map(r.TextStyles, func(s text.Style, _ int) resource.ID {
		return text.ResourceID(s.Key)
	})
}

// Replay reads back the text styles of a create that carried an idempotency key.
func (s *Service) Replay() bind.Replay[CreateResponse, text.Key] {
	return bind.Replay[CreateResponse, text.Key]{
		Index: s.internal.Idempotency(),
		Keys: func(res CreateResponse) []text.Key {
			return lo.Map(
				res.TextStyles,
				func(s text.Style, _ int) text.Key { return s.Key },
			)
		},
		Retrieve: func(
			ctx context.Context,
			tx gorp.Tx,
			rec gorp.IdempotencyRecord[text.Key],
		) (CreateResponse, error) {
			var res CreateResponse
			if err := s.internal.NewRetrieve().
				Where(text.MatchKeys(rec.Keys...)).
				Entries(&res.TextStyles).
				Exec(ctx, tx); err != nil {
				return CreateResponse{}, err
			}
			return res, nil
		},
	}
}

// Create creates the text styles. It returns a validation error when a text style is
// not valid, a text style with its key exists, or another one has its name in its
// project.
func (s *Service) Create(
	ctx context.Context,
	tx gorp.Tx,
	req CreateRequest,
) (CreateResponse, error) {
	if err := s.internal.NewWriter(tx).
		WithDispatchKey(req.DispatchKey).
		WithRenameIfTaken(req.RenameIfTaken).
		CreateMany(ctx, req.TextStyles); err != nil {
		return CreateResponse{}, err
	}
	return CreateResponse{TextStyles: req.TextStyles}, nil
}

var _ bind.Named = RetrieveRequest{}

// Named implements bind.Named. It returns the text styles that the top level of Where
// selects by key.
func (r RetrieveRequest) Named() []resource.ID {
	if r.Where == nil {
		return nil
	}
	return bind.Keys(r.Where.Key, text.ResourceID)
}

// Retrieve returns the text styles that req selects and that the subject can retrieve,
// with their uses when the request asks for them. Every subject can retrieve the
// built-in ones.
func (s *Service) Retrieve(
	ctx context.Context,
	snap bind.Snapshot,
	req RetrieveRequest,
) (RetrieveResponse, error) {
	res := RetrieveResponse{Seq: snap.Seq()}
	q, err := ApplyRetrieve(req, s.internal.NewRetrieve().Entries(&res.TextStyles))
	if err != nil {
		return RetrieveResponse{}, err
	}
	if err = q.Where(bind.Filter(snap, text.Match)).Exec(ctx, snap); err != nil {
		return RetrieveResponse{}, err
	}
	if req.IncludeUses {
		if err = s.fillUses(ctx, snap, res.TextStyles); err != nil {
			return RetrieveResponse{}, err
		}
	}
	return res, nil
}

// fillUses sets the uses of each text style, leaving out the records that the subject
// cannot retrieve. A text style with no readable uses gets empty uses, so the response
// tells it apart from a text style whose uses were not asked for.
func (s *Service) fillUses(
	ctx context.Context,
	snap bind.Snapshot,
	styles []text.Style,
) error {
	for i := range styles {
		uses, err := s.internal.Uses(ctx, snap, styles[i].Key)
		if err != nil {
			return err
		}
		styles[i].Uses = lo.Filter(
			uses,
			func(id resource.ID, _ int) bool { return snap.Allowed(id) },
		)
	}
	return nil
}

// RetrieveBuiltinsResponse holds the built-in text styles.
type RetrieveBuiltinsResponse struct {
	// TextStyles are the built-in text styles with their shipped values.
	TextStyles []text.Style `json:"text_styles"`
}

// RetrieveBuiltins returns the text styles that the Core ships, with their shipped
// values. Any signed-in subject can read them.
func (s *Service) RetrieveBuiltins(
	context.Context,
	struct{},
) (RetrieveBuiltinsResponse, error) {
	return RetrieveBuiltinsResponse{TextStyles: text.Builtins()}, nil
}

// DispatchRequest carries an action sequence to apply to one text style.
type DispatchRequest = actions.DispatchRequest[text.Key, text.Action]

// DispatchResponse is the response to a dispatch. Its actions are always empty, as the
// Core adds none.
type DispatchResponse = actions.DispatchResponse[text.Action]

// Dispatch applies the actions to the text style atomically. Subscribers to the text
// style action signals receive them after the transaction commits.
func (s *Service) Dispatch(
	ctx context.Context,
	tx gorp.Tx,
	req DispatchRequest,
) (DispatchResponse, error) {
	return actions.NoneAdded[text.Action](
		s.internal.NewWriter(tx).
			WithDispatchKey(req.DispatchKey).
			Apply(ctx, req.Key, req.Actions...),
	)
}

// DeleteRequest selects the text styles to delete.
type DeleteRequest struct {
	// Keys are the keys of the text styles to delete.
	Keys []text.Key `json:"keys"`
}

// Delete deletes the text styles. A key that matches no text style is ignored. It
// returns a validation error for a built-in text style, and then deletes none of them.
func (s *Service) Delete(
	ctx context.Context,
	tx gorp.Tx,
	req DeleteRequest,
) (struct{}, error) {
	return struct{}{}, s.internal.NewWriter(tx).Delete(ctx, req.Keys...)
}
