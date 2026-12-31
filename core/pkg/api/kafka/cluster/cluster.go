// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package cluster serves the Kafka cluster routes.
package cluster

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/kafka/cluster"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for the Kafka cluster API service.
type ServiceConfig struct {
	// Cluster stores and retrieves clusters.
	//
	// [REQUIRED]
	Cluster *cluster.Service
	// Status retrieves cluster statuses.
	//
	// [REQUIRED]
	Status *status.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Cluster = override.Nil(c.Cluster, other.Cluster)
	c.Status = override.Nil(c.Status, other.Status)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("cluster", c.Cluster)
	v.NotNil("status", c.Status)
	return v.Error()
}

// Service serves the Kafka cluster routes.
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
	// CreateRequest carries the clusters to create.
	CreateRequest struct {
		// Clusters are the clusters to store. A nil key mints a new one.
		Clusters []cluster.Cluster `json:"clusters" msgpack:"clusters"`
		// RenameIfTaken gives a cluster whose name is taken the first free number, such
		// as "PLC (1)". Without it, a taken name fails the create.
		RenameIfTaken bool `json:"rename_if_taken" msgpack:"rename_if_taken"`
	}
	// CreateResponse carries the created clusters with their keys.
	CreateResponse struct {
		// Clusters are the stored clusters, without their statuses.
		Clusters []cluster.Cluster `json:"clusters" msgpack:"clusters"`
	}
)

var _ bind.Returns = CreateResponse{}

// Returned implements bind.Returns.
func (r CreateResponse) Returned() []resource.ID {
	return lo.Map(r.Clusters, func(e cluster.Cluster, _ int) resource.ID {
		return cluster.ResourceID(e.Key)
	})
}

// Replay reads back the Kafka clusters of a create that carried an idempotency key.
func (s *Service) Replay() bind.Replay[CreateResponse, cluster.Key] {
	return bind.Replay[CreateResponse, cluster.Key]{
		Index: s.cfg.Cluster.Idempotency(),
		Keys: func(res CreateResponse) []cluster.Key {
			return lo.Map(
				res.Clusters,
				func(e cluster.Cluster, _ int) cluster.Key { return e.Key },
			)
		},
		Retrieve: func(
			ctx context.Context,
			tx gorp.Tx,
			rec gorp.IdempotencyRecord[cluster.Key],
		) (CreateResponse, error) {
			var res CreateResponse
			if err := s.cfg.Cluster.NewRetrieve().
				Where(cluster.MatchKeys(rec.Keys...)).
				Entries(&res.Clusters).
				Exec(ctx, tx); err != nil {
				return CreateResponse{}, err
			}
			for i := range res.Clusters {
				res.Clusters[i].Status = nil
			}
			return res, nil
		},
	}
}

// Create stores the given clusters.
func (s *Service) Create(
	ctx context.Context,
	tx gorp.Tx,
	req CreateRequest,
) (CreateResponse, error) {
	w := s.cfg.Cluster.NewWriter(tx).WithRenameIfTaken(req.RenameIfTaken)
	for i := range req.Clusters {
		req.Clusters[i].Status = nil
		if err := w.Create(ctx, &req.Clusters[i]); err != nil {
			return CreateResponse{}, err
		}
	}
	return CreateResponse{Clusters: req.Clusters}, nil
}

// DispatchRequest carries an action sequence to apply to one cluster.
type DispatchRequest = actions.DispatchRequest[cluster.Key, cluster.Action]

// Dispatch applies the action sequence to the cluster atomically. Subscribers to
// sy_kafka_cluster_action_set receive the sequence after the transaction commits.
func (s *Service) Dispatch(
	ctx context.Context,
	tx gorp.Tx,
	req DispatchRequest,
) (struct{}, error) {
	return struct{}{}, s.cfg.Cluster.NewWriter(tx).
		WithDispatchKey(req.DispatchKey).
		Apply(ctx, req.Key, req.Actions...)
}

// DeleteRequest carries the keys of the clusters to delete.
type DeleteRequest struct {
	// Keys selects the clusters to delete.
	Keys []cluster.Key `json:"keys" msgpack:"keys"`
}

// Delete removes the given clusters with their statuses.
func (s *Service) Delete(
	ctx context.Context,
	tx gorp.Tx,
	req DeleteRequest,
) (struct{}, error) {
	return struct{}{}, s.cfg.Cluster.NewWriter(tx).Delete(ctx, req.Keys...)
}

var _ bind.Named = RetrieveRequest{}

// Named implements bind.Named. It returns the clusters that the top level of Where
// selects by key.
func (r RetrieveRequest) Named() []resource.ID {
	if r.Where == nil {
		return nil
	}
	return bind.Keys(r.Where.Key, cluster.ResourceID)
}

// Retrieve returns the clusters that req selects and that the subject can retrieve.
func (s *Service) Retrieve(
	ctx context.Context,
	snap bind.Snapshot,
	req RetrieveRequest,
) (RetrieveResponse, error) {
	res := RetrieveResponse{Seq: snap.Seq()}
	q, err := ApplyRetrieve(req, s.cfg.Cluster.NewRetrieve().Entries(&res.Clusters))
	if err != nil {
		return RetrieveResponse{}, err
	}
	if err := q.Where(bind.Filter(snap, cluster.Match)).Exec(ctx, snap); err != nil {
		return RetrieveResponse{}, err
	}
	if !req.IncludeStatus {
		return res, nil
	}
	ids := lo.Map(res.Clusters, func(srv cluster.Cluster, _ int) resource.ID {
		return srv.ResourceID()
	})
	statuses, err := s.cfg.Status.Join[cluster.StatusDetails](ctx, snap, ids)
	if err != nil {
		return RetrieveResponse{}, err
	}
	for i, st := range statuses {
		res.Clusters[i].Status = st
	}
	return res, nil
}
