// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apicalculation "github.com/synnaxlabs/synnax/pkg/api/calculation"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Calculated channel diagnostics check", func() {
	It("Should keep the diagnostics of a create that makes an output and does not "+
		"compile, and make no output", func(ctx SpecContext) {
		u := MustSucceed(rbactestutil.CreateUser(
			ctx,
			db,
			rbacSvc,
			userSvc,
			user.User{Name: "diagnostics-" + uuid.New().String()},
		))
		grantOn(
			ctx,
			u.ResourceID(),
			access.AllActions,
			resource.ID{Type: resource.TypeChannel},
			resource.ID{Type: resource.TypeCalculation},
		)
		name := UniqueChannelName()
		_, err := createCalculations(AuthedCtx(ctx, u), apicalculation.CreateRequest{
			Calculations: []apicalculation.Input{{
				Name: name,
				Calculation: calculation.Calculation{
					Expression: "return missing * 2",
				},
			}},
		})
		Expect(err).To(MatchError(ContainSubstring("missing")))
		_, ok := errors.AsType[*diagnostics.Diagnostics](err)
		Expect(ok).To(BeTrue(), "%v holds diagnostics", err)
		pathErr := MustBeOK(errors.AsType[validate.PathError](err))
		Expect(pathErr.Path).To(Equal([]string{"calculations", "0", "expression"}))
		Expect(MustSucceed(channelSvc.NewRetrieve().
			Where(channel.MatchHandles(name, name+"_time")).
			Exists(ctx, db))).To(BeFalse())
	})
})
