// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package builtin

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
)

// ProvisionResult contains the keys of all provisioned built-in roles.
type ProvisionResult struct {
	// OwnerKey is the key of the Owner role.
	OwnerKey role.Key
	// EngineerKey is the key of the Engineer role.
	EngineerKey role.Key
	// ManagingCoreKey is the key of the Managing Core role.
	ManagingCoreKey role.Key
	// OperatorKey is the key of the Operator role.
	OperatorKey role.Key
	// DriverKey is the key of the Driver role, which every rack holds.
	DriverKey role.Key
	// ViewerKey is the key of the Viewer role.
	ViewerKey role.Key
}

// Provision creates each built-in role and policy that is missing, with its shipped
// values. It never changes one that exists.
func Provision(
	ctx context.Context,
	db *gorp.DB,
	policySvc *policy.Service,
	roleSvc *role.Service,
) (ProvisionResult, error) {
	err := db.WithTx(ctx, func(tx gorp.Tx) error {
		roles := roleSvc.NewWriter(tx, true)
		policies := policySvc.NewWriter(tx, true)
		for _, b := range Roles() {
			exists, err := roleSvc.NewRetrieve().
				Where(role.MatchKeys(b.Role.Key)).
				Exists(ctx, tx)
			if err != nil {
				return err
			}
			if !exists {
				if err = roles.Create(ctx, &b.Role); err != nil {
					return err
				}
			}
			for _, p := range b.Policies {
				if exists, err = policySvc.NewRetrieve().
					Where(policy.MatchKeys(p.Key)).
					Exists(ctx, tx); err != nil {
					return err
				}
				if !exists {
					if err = policies.Create(ctx, &p); err != nil {
						return err
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		return ProvisionResult{}, err
	}
	return ProvisionResult{
		OwnerKey:        ownerKey,
		EngineerKey:     engineerKey,
		ManagingCoreKey: managingCoreKey,
		OperatorKey:     operatorKey,
		DriverKey:       driverKey,
		ViewerKey:       viewerKey,
	}, nil
}
