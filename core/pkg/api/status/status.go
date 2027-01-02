// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package status exposes statuses to clients of the Core API. Clients set, retrieve,
// and delete statuses through it.
package status

import (
	"context"
	"encoding/json/v2"
	"slices"
	"strconv"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for the status API service.
type ServiceConfig struct {
	// Status stores and retrieves statuses.
	//
	// [REQUIRED]
	Status *status.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Status = override.Nil(c.Status, other.Status)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("status", c.Status)
	return v.Error()
}

type Service struct {
	internal *status.Service
}

func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{
		internal: cfg.Status,
	}, nil
}

func decodeDetails[D any](details any) (D, error) {
	var decoded D
	b, err := json.Marshal(details)
	if err != nil {
		return decoded, errors.Wrap(validate.ErrValidation, err.Error())
	}
	if err = json.Unmarshal(b, &decoded); err != nil {
		var zero D
		return zero, errors.Wrap(validate.ErrValidation, err.Error())
	}
	return decoded, nil
}

// resolveDetails returns an error at the owner or details path if the owner of s
// cannot decode its details, since such a status fails every read. A rack status takes
// its decoded details, so a status sent without them reads as not running in every
// client.
func resolveDetails(s *status.Status[any]) error {
	if s.Owner == nil {
		return nil
	}
	var err error
	switch s.Owner.Type {
	case resource.TypeTask:
		_, err = decodeDetails[task.StatusDetails](s.Details)
	case resource.TypeRack:
		var details rack.StatusDetails
		if details, err = decodeDetails[rack.StatusDetails](s.Details); err == nil {
			s.Details = details
		}
	case resource.TypeChannel, resource.TypeCalculation:
		_, err = decodeDetails[struct{}](s.Details)
	case resource.TypeArc, resource.TypeBuiltin, resource.TypeFramer,
		resource.TypeGroup, resource.TypeLabel, resource.TypeLineplot, resource.TypeLog,
		resource.TypeNode, resource.TypePanel, resource.TypePolicy,
		resource.TypeProject, resource.TypeRange, resource.TypeRole,
		resource.TypeSchematic, resource.TypeSchematicSymbol,
		resource.TypeStatus, resource.TypeTable, resource.TypeUser, resource.TypeVideo,
		resource.TypeView,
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
		resource.TypeRTSPCamera:
	case resource.TypeDevice:
		fallthrough
	default:
		return validate.PathedError(errors.Wrapf(
			validate.ErrValidation,
			"unknown owner type %s",
			s.Owner.Type,
		), "owner")
	}
	return validate.PathedError(err, "details")
}

// SetRequest is a request to set (create or update) statuses in the cluster.
type SetRequest struct {
	// Statuses are the statuses to set. A status with an owner goes to the status its
	// owner holds, whatever key it carries. An update keeps the stored owner.
	Statuses []status.Status[any] `json:"statuses"`
}

// SetResponse is a response to a SetRequest.
type SetResponse struct {
	// Statuses are the statuses as stored, with their resolved keys and labels.
	Statuses []status.Status[any] `json:"statuses"`
}

// Set creates or updates the statuses in order. It returns a validation error if a
// status carries details that its resolved owner cannot decode. On error, tx keeps the
// writes of earlier statuses.
func (s *Service) Set(
	ctx context.Context,
	tx gorp.Tx,
	req SetRequest,
) (SetResponse, error) {
	w := s.internal.NewWriter(tx)
	for i := range req.Statuses {
		st := &req.Statuses[i]
		if err := w.Resolve(ctx, st); err != nil {
			return SetResponse{}, err
		}
		if err := resolveDetails(st); err != nil {
			return SetResponse{}, validate.PathedError(err, "statuses", strconv.Itoa(i))
		}
		if err := w.Set(ctx, st); err != nil {
			return SetResponse{}, err
		}
	}
	return SetResponse(req), nil
}

// SetByKeyOrNameRequest is a request to upsert a status by key or by name.
type SetByKeyOrNameRequest struct {
	// KeyOrName is either an existing status key or a status name to match.
	KeyOrName string `json:"key_or_name"`
	// Message is the new status message.
	Message string `json:"message"`
	// Variant is the new status variant.
	Variant status.Variant `json:"variant"`
	// Time is when the status was set. A zero time or a time later than now means now.
	// A set older than the stored status does not replace it.
	Time telem.TimeStamp `json:"time"`
}

// SetByKeyOrNameResponse is a response to a SetByKeyOrNameRequest.
type SetByKeyOrNameResponse struct {
	// Key is the key of the upserted status.
	Key status.Key `json:"key"`
	// MultipleMatches reports whether more than one status that the subject can
	// retrieve or update matched by name.
	MultipleMatches bool `json:"multiple_matches"`
}

var _ bind.Returns = SetByKeyOrNameResponse{}

// Returned implements bind.Returns, so a set that does not replace a newer status needs
// retrieve on it.
func (r SetByKeyOrNameResponse) Returned() []resource.ID {
	return []resource.ID{status.ResourceID(r.Key)}
}

// SetByKeyOrName upserts a status by key or by name. A name matches only the statuses
// that rights allow the subject to retrieve or update. When only other statuses have
// the name, it returns an error that wraps access.ErrDenied and names no status.
func (s *Service) SetByKeyOrName(
	ctx context.Context,
	tx gorp.Tx,
	rights rbac.Rights,
	req SetByKeyOrNameRequest,
) (SetByKeyOrNameResponse, error) {
	if !req.Variant.IsValid() {
		return SetByKeyOrNameResponse{}, errors.Wrap(
			validate.ErrValidation,
			"invalid status variant",
		)
	}
	matches, err := s.internal.ResolveKeyOrName(ctx, tx, req.KeyOrName)
	if err != nil {
		return SetByKeyOrNameResponse{}, err
	}
	retrievable := rights.Allowed(access.ActionRetrieve)
	updatable := rights.Allowed(access.ActionUpdate)
	named := len(matches) > 0
	matches = slices.DeleteFunc(matches, func(st status.Status[any]) bool {
		id := status.ResourceID(st.Key)
		return st.Key != req.KeyOrName && !retrievable(id) && !updatable(id)
	})
	if named && len(matches) == 0 {
		// The subject could not match a new status either, so each set would create one
		// more status with the name.
		return SetByKeyOrNameResponse{}, access.Denied(
			auth.GetSubject(ctx),
			access.ActionUpdate,
			resource.ID{Type: resource.TypeStatus},
		)
	}
	st, newer := status.SetTarget(
		matches,
		req.KeyOrName,
		req.Message,
		string(req.Variant),
		req.Time,
	)
	res := SetByKeyOrNameResponse{Key: st.Key, MultipleMatches: len(matches) > 1}
	if !newer {
		return res, nil
	}
	if err := s.internal.NewWriter(tx).Set(ctx, &st); err != nil {
		return SetByKeyOrNameResponse{}, err
	}
	return res, nil
}

var _ bind.Named = RetrieveRequest{}

// Named implements bind.Named. It returns the statuses that the top level of Where
// selects by key.
func (r RetrieveRequest) Named() []resource.ID {
	if r.Where == nil {
		return nil
	}
	return bind.Keys(r.Where.Key, status.ResourceID)
}

// Retrieve returns the statuses that req selects and that the subject can retrieve.
func (s *Service) Retrieve(
	ctx context.Context,
	snap bind.Snapshot,
	req RetrieveRequest,
) (RetrieveResponse, error) {
	res := RetrieveResponse{Statuses: []status.Status[any]{}, Seq: snap.Seq()}
	q, err := ApplyRetrieve(req, s.internal.NewRetrieve[any]().Entries(&res.Statuses))
	if err != nil {
		return RetrieveResponse{}, err
	}
	if err = q.Where(bind.Filter(snap, status.Match[any])).Exec(ctx, snap); err != nil {
		return RetrieveResponse{}, err
	}
	return res, nil
}

// DispatchRequest carries an action sequence to apply to a single status.
type DispatchRequest = actions.DispatchRequest[status.Key, status.Action]

// DispatchResponse is the response to a dispatch. Its actions are always empty, as the
// Core adds none.
type DispatchResponse = actions.DispatchResponse[status.Action]

// Dispatch applies the action sequence to the target status atomically. Subscribers to
// the status action signals receive the sequence after the transaction commits.
func (s *Service) Dispatch(
	ctx context.Context,
	tx gorp.Tx,
	req DispatchRequest,
) (DispatchResponse, error) {
	return actions.NoneAdded[status.Action](
		s.internal.NewWriter(tx).
			WithDispatchKey(req.DispatchKey).
			Apply(ctx, req.Key, req.Actions...),
	)
}

type DeleteRequest struct {
	// Keys are the keys of the statuses to delete.
	Keys []status.Key `json:"keys"`
}

func (s *Service) Delete(
	ctx context.Context,
	tx gorp.Tx,
	req DeleteRequest,
) (struct{}, error) {
	return struct{}{}, s.internal.NewWriter(tx).Delete(ctx, req.Keys...)
}
