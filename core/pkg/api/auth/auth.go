// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package auth authenticates requests to the Core API. It tells clients which login
// methods the Core accepts, and its middleware puts the session of each request on the
// request context.
package auth

import (
	"context"
	"slices"

	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/service/auth/oidc"
	"github.com/synnaxlabs/synnax/pkg/service/auth/oidc/invite"
	"github.com/synnaxlabs/synnax/pkg/service/auth/password"
	"github.com/synnaxlabs/synnax/pkg/service/avatar"
	"github.com/synnaxlabs/synnax/pkg/service/node"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/types"
	"github.com/synnaxlabs/x/validate"
)

// HeldTables returns the tables of the records that a user or rack holds: its API keys,
// password, provider links, invites, sessions, and avatar, for bind.ServiceConfig.Held.
func HeldTables() []string {
	return []string{
		types.Name[apikey.APIKey](),
		types.Name[password.Password](),
		types.Name[auth.Session](),
		types.Name[oidc.Link](),
		types.Name[invite.Invite](),
		types.Name[avatar.Avatar](),
	}
}

// CredentialTables returns the tables of HeldTables whose records let a caller log in
// as the holder, for bind.ServiceConfig.Credentials.
func CredentialTables() []string {
	return []string{
		types.Name[apikey.APIKey](),
		types.Name[password.Password](),
		types.Name[oidc.Link](),
		types.Name[invite.Invite](),
	}
}

// MirrorTables returns the tables of the records that a session keeps beside it and a
// reset provider link leaves behind, for bind.ServiceConfig.Mirrors.
func MirrorTables() []string {
	return []string{
		types.Name[auth.EndedSession](),
		types.Name[auth.SessionOrigin](),
		types.Name[oidc.UnlinkedAccount](),
	}
}

// ClusterInfo is general information about the cluster and node that the request was
// sent to.
type ClusterInfo struct {
	// ClusterKey is the key of the cluster.
	ClusterKey string `json:"cluster_key"`
	// NodeVersion is the current version of the Synnax Core being used.
	NodeVersion string `json:"node_version"`
	// NodeKey is the key of the node in the cluster that the request was sent to.
	NodeKey node.Key `json:"node_key"`
	// NodeTime is the time of the node that the request was sent to.
	NodeTime telem.TimeStamp `json:"node_time"`
}

// ServiceConfig is the configuration for the auth API service.
type ServiceConfig struct {
	// Auth reports the login methods the Core accepts.
	//
	// [REQUIRED]
	Auth *auth.Service
	// OIDC lists where to log in through each provider.
	//
	// [REQUIRED]
	OIDC *oidc.Service
	// APIKey reports the maximum lifetime of an API key.
	//
	// [REQUIRED]
	APIKey *apikey.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Auth = override.Nil(c.Auth, other.Auth)
	c.OIDC = override.Nil(c.OIDC, other.OIDC)
	c.APIKey = override.Nil(c.APIKey, other.APIKey)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("auth", c.Auth)
	v.NotNil("oidc", c.OIDC)
	v.NotNil("api_key", c.APIKey)
	return v.Error()
}

// Service lists the login methods the Core accepts.
type Service struct {
	auth   *auth.Service
	oidc   *oidc.Service
	apiKey *apikey.Service
}

// NewService opens a new auth API service.
func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{auth: cfg.Auth, oidc: cfg.OIDC, apiKey: cfg.APIKey}, nil
}

// OIDCLogin is where a client sends a person to log in through a provider.
type OIDCLogin struct {
	// Provider is the name of the provider.
	Provider string `json:"provider"`
	// Issuer is the provider's issuer URL, which the links of its accounts hold.
	Issuer string `json:"issuer"`
	// AuthorizationEndpoint is the provider's login address.
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	// ClientID is the Core's client ID at the provider.
	ClientID string `json:"client_id"`
}

// MethodsResponse lists the login methods the Core accepts.
type MethodsResponse struct {
	// Methods are the accepted login methods, sorted.
	Methods []auth.Method `json:"methods"`
	// Providers are where to log in through each OpenID Connect provider that the Core
	// has reached. It is empty when the Core does not accept the oidc method.
	Providers []OIDCLogin `json:"providers"`
	// APIKeyMaxLifetime is the longest lifetime of a new API key. Zero means no limit.
	APIKeyMaxLifetime telem.TimeSpan `json:"api_key_max_lifetime"`
}

// Methods returns the login methods the Core accepts. It needs no session.
func (s *Service) Methods(context.Context, struct{}) (MethodsResponse, error) {
	res := MethodsResponse{
		Methods:           s.auth.Methods(),
		Providers:         []OIDCLogin{},
		APIKeyMaxLifetime: s.apiKey.MaxLifetime(),
	}
	if slices.Contains(res.Methods, auth.MethodOIDC) {
		for _, l := range s.oidc.Logins() {
			res.Providers = append(res.Providers, OIDCLogin{
				Provider:              l.Provider,
				Issuer:                l.Issuer,
				AuthorizationEndpoint: l.AuthorizationEndpoint,
				ClientID:              l.ClientID,
			})
		}
	}
	return res, nil
}
