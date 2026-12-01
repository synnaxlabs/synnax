// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package certificate exposes certificates to clients of the Core API. Devices use
// these certificates to secure their connections.
package certificate

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// OwnedTables returns the tables of the records that a rack can own, so the write
// binder lets the rack change them without other access. A file certificate is owned
// by the rack it uses.
func OwnedTables() []string { return []string{string(resource.TypeCertificate)} }

// ServiceConfig is the configuration for the certificate API service.
type ServiceConfig struct {
	// Certificate stores certificates.
	//
	// [REQUIRED]
	Certificate *certificate.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Certificate = override.Nil(c.Certificate, other.Certificate)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New("api.certificate")
	v.NotNil("certificate", c.Certificate)
	return v.Error()
}

// Service is the API for certificates.
type Service struct {
	internal *certificate.Service
}

// NewService opens a Service with the given configuration.
func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{internal: cfg.Certificate}, nil
}

type (
	// Key is the key of a certificate.
	Key = certificate.Key
	// Certificate is a certificate as the API returns it.
	Certificate = certificate.Certificate
)

// Input is a certificate to create or replace.
type Input struct {
	// PrivateKeyFile is the name of the private key file of a file certificate, in the
	// secrets folder of the rack.
	PrivateKeyFile *string `json:"private_key_file"`
	// Details describes the leaf of a file certificate, as the file browser read it.
	Details *certificate.Details `json:"details"`
	// Source is where the contents live: stored or file.
	Source secret.Source `json:"source"`
	// Name is the name of the certificate.
	Name string `json:"name"`
	// Pem is the leaf-first chain of a stored certificate.
	Pem string `json:"pem"`
	// PrivateKeyPem is the PEM private key of a stored certificate. The Core saves it
	// as a secret, and no endpoint returns it.
	PrivateKeyPem string `json:"private_key_pem"`
	// CertificatePath is the path of a file certificate on the computer that uses it.
	CertificatePath string `json:"certificate_path"`
	// Key is the key of the certificate. On set, it selects the certificate to replace.
	// On create, it is the key of the new certificate, and create fails when it exists.
	// A zero key creates a certificate with a new key.
	Key Key `json:"key"`
	// Rack is the rack that reads the files of a file certificate.
	Rack rack.Key `json:"rack"`
}

func (in Input) certificate() (Certificate, error) {
	base := certificate.Base{Key: in.Key, Name: in.Name}
	v := validate.New("certificate")
	var c Certificate
	switch in.Source {
	case secret.SourceStored:
		const msg = "must be empty for a stored certificate"
		v.Ternary("certificate_path", in.CertificatePath != "", msg)
		v.Ternary("private_key_file", in.PrivateKeyFile != nil, msg)
		v.Ternary("rack", in.Rack != 0, msg)
		c.Variant = certificate.StoredCertificate{Base: base, Pem: in.Pem}
	case secret.SourceFile:
		v.Ternary("pem", in.Pem != "", "must be empty for a file certificate")
		c.Variant = certificate.FileCertificate{
			Base:            base,
			CertificatePath: in.CertificatePath,
			PrivateKeyFile:  in.PrivateKeyFile,
			Details:         in.Details,
			Rack:            in.Rack,
		}
	default:
		v.Ternaryf("source", true, "must be stored or file, not %q", in.Source)
	}
	if err := v.Error(); err != nil {
		return Certificate{}, err
	}
	return c, nil
}

// CreateRequest holds the certificates to create.
type CreateRequest struct {
	// Certificates are the certificates to create.
	Certificates []Input `json:"certificates"`
}

// CreateResponse holds the created certificates.
type CreateResponse struct {
	// Certificates are the created certificates, with their keys.
	Certificates []Certificate `json:"certificates"`
}

// Create creates the certificates. A private key is saved as a secret that the
// certificate uses. It returns a validation error when a certificate with one of the
// keys exists.
func (s *Service) Create(
	ctx context.Context,
	tx gorp.Tx,
	req CreateRequest,
) (CreateResponse, error) {
	certs, err := write(ctx, req.Certificates, s.internal.NewWriter(tx).Create)
	return CreateResponse{Certificates: certs}, err
}

// SetRequest holds the certificates to create or replace.
type SetRequest struct {
	// Certificates are the certificates to create or replace.
	Certificates []Input `json:"certificates"`
}

// SetResponse holds the saved certificates.
type SetResponse struct {
	// Certificates are the saved certificates, with their keys.
	Certificates []Certificate `json:"certificates"`
}

// Set creates the certificates, or replaces those whose key exists. A private key is
// saved as a secret that the certificate uses.
func (s *Service) Set(
	ctx context.Context,
	tx gorp.Tx,
	req SetRequest,
) (SetResponse, error) {
	certs, err := write(ctx, req.Certificates, s.internal.NewWriter(tx).Set)
	return SetResponse{Certificates: certs}, err
}

func write(
	ctx context.Context,
	inputs []Input,
	write func(context.Context, *Certificate, []byte) error,
) ([]Certificate, error) {
	certs := make([]Certificate, len(inputs))
	for i, in := range inputs {
		c, err := in.certificate()
		if err != nil {
			return nil, err
		}
		if err = write(ctx, &c, []byte(in.PrivateKeyPem)); err != nil {
			return nil, err
		}
		certs[i] = c
	}
	return certs, nil
}

var _ bind.Named = RetrieveRequest{}

// Named implements bind.Named. It returns the certificates that the top level of Where
// selects by key.
func (r RetrieveRequest) Named() []resource.ID {
	if r.Where == nil {
		return nil
	}
	return bind.Keys(r.Where.Key, certificate.ResourceID)
}

// Retrieve returns the certificates that the request selects and that the subject can
// retrieve, with their uses when the request asks for them.
func (s *Service) Retrieve(
	ctx context.Context,
	snap bind.Snapshot,
	req RetrieveRequest,
) (RetrieveResponse, error) {
	var res RetrieveResponse
	q, err := ApplyRetrieve(req, s.internal.NewRetrieve().Entries(&res.Certificates))
	if err != nil {
		return RetrieveResponse{}, err
	}
	if err = q.Where(bind.Filter(snap, certificate.Match)).Exec(ctx, snap); err != nil {
		return RetrieveResponse{}, err
	}
	if req.IncludeUses {
		if err = s.fillUses(ctx, snap, res.Certificates); err != nil {
			return RetrieveResponse{}, err
		}
	}
	return res, nil
}

// fillUses sets the uses of each certificate, leaving out the resources the subject
// cannot retrieve. A certificate with no readable uses gets empty uses.
func (s *Service) fillUses(
	ctx context.Context,
	snap bind.Snapshot,
	certs []certificate.Certificate,
) error {
	for i := range certs {
		base := certs[i].Base()
		uses, err := s.internal.Uses(ctx, snap, base.Key)
		if err != nil {
			return err
		}
		base.Uses = snap.Visible(uses)
		certs[i].SetBase(base)
	}
	return nil
}

// DispatchRequest carries an action sequence to apply to a single certificate.
// DispatchKey is a client-generated identifier for the batch, echoed on the broadcast
// so the sender recognizes its own echo.
type DispatchRequest = actions.DispatchRequest[certificate.Key, certificate.Action]

// DispatchResponse is the response to a dispatch. Its actions are the PEM changes that
// the Core broadcasts in place of each replace.
type DispatchResponse = actions.DispatchResponse[certificate.Action]

// Dispatch applies the action sequence to the target certificate atomically.
// Subscribers to the certificate action signals receive the sequence after the
// transaction commits.
func (s *Service) Dispatch(
	ctx context.Context,
	tx gorp.Tx,
	req DispatchRequest,
) (DispatchResponse, error) {
	added, err := s.internal.NewWriter(tx).
		WithDispatchKey(req.DispatchKey).
		Apply(ctx, req.Key, req.Actions...)
	if err != nil {
		return DispatchResponse{}, err
	}
	return DispatchResponse{Actions: added}, nil
}

// DeleteRequest selects the certificates to delete.
type DeleteRequest struct {
	// Keys selects the certificates to delete.
	Keys []Key `json:"keys"`
}

// Delete deletes the certificates, the secrets that hold their private keys, and their
// expiry statuses.
func (s *Service) Delete(
	ctx context.Context,
	tx gorp.Tx,
	req DeleteRequest,
) (struct{}, error) {
	return struct{}{}, s.internal.NewWriter(tx).Delete(ctx, req.Keys...)
}

// RefreshRequest holds the details that a rack read from the file of a file
// certificate.
type RefreshRequest struct {
	// Details describes the leaf that the rack read.
	Details certificate.Details `json:"details"`
	// Key is the key of the file certificate.
	Key Key `json:"key"`
}

var errRefreshSubject = errors.Wrap(
	access.ErrDenied,
	"only a rack can refresh a certificate",
)

// Refresh saves the details that a rack read from the file of a file certificate, and
// writes its expiry status. Only the rack that the certificate names may call it. Any
// other subject gets an error that wraps access.ErrDenied. It returns
// query.ErrNotFound when the certificate does not exist, and a validation error for a
// stored certificate.
func (s *Service) Refresh(
	ctx context.Context,
	tx gorp.Tx,
	req RefreshRequest,
) (struct{}, error) {
	subject := auth.GetSubject(ctx)
	if subject.Type != resource.TypeRack {
		return struct{}{}, errRefreshSubject
	}
	var c Certificate
	if err := s.internal.NewRetrieve().
		Where(certificate.MatchKeys(req.Key)).
		Entry(&c).
		Exec(ctx, tx); err != nil {
		return struct{}{}, err
	}
	file, ok := c.Variant.(certificate.FileCertificate)
	if !ok {
		v := validate.New("refresh")
		v.Ternaryf(
			"key",
			true,
			"certificate %q is stored, so the Core reads its details",
			c.Base().Name,
		)
		return struct{}{}, v.Error()
	}
	if file.Rack.ResourceID() != subject {
		return struct{}{}, errors.Wrapf(
			access.ErrDenied,
			"certificate %q is read by %s, not %s",
			file.Name,
			file.Rack.ResourceID(),
			subject,
		)
	}
	file.Details = &req.Details
	c.Variant = file
	return struct{}{}, s.internal.NewWriter(tx).Set(ctx, &c, nil)
}
