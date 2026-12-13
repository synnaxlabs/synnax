// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil provides test helpers for named colors.
package testutil

import (
	"context"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	xcolor "github.com/synnaxlabs/x/color"
	"github.com/synnaxlabs/x/testutil"
)

// CreateNamed creates a named color with name and the light color hex through svc.
func CreateNamed(
	ctx context.Context,
	db *gorp.DB,
	svc *color.Service,
	name, hex string,
) color.Named {
	ginkgo.GinkgoHelper()
	n := color.Named{Name: name, Light: testutil.MustSucceed(xcolor.Parse(hex))}
	gomega.Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.NewWriter(tx).Create(ctx, &n)
	})).To(gomega.Succeed())
	return n
}

// Ref returns a reference to the named color n.
func Ref(n color.Named) *color.Ref {
	return &color.Ref{Variant: color.NamedRef{Key: n.Key}}
}
