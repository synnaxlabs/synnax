// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/gorp"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/x/testutil"
)

// NewBinder opens a bind.Service that checks access through the task holders and RBAC
// of svc and the held tables of the API.
func NewBinder(db *gorp.DB, svc *service.Layer) *bind.Service {
	ginkgo.GinkgoHelper()
	return testutil.MustSucceed(bind.NewService(bind.ServiceConfig{
		IdempotencySecret: svc.IdempotencySecret,
		Holders:           svc.TaskHolders,
		DB:                db,
		RBAC:              svc.RBAC,
		Held:              apiauth.HeldTables(),
	}))
}
