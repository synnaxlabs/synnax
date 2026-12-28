// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil provides scales for the specs of the services whose inputs use them.
package testutil

import (
	"context"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/x/curve"
)

// Create creates a scale in db that takes unit and has a linear curve.
func Create(
	ctx context.Context,
	db *gorp.DB,
	scales *scale.Service,
	unit string,
) (scale.Key, error) {
	created := []scale.Scale{{
		Name:      uuid.New().String(),
		InputUnit: unit,
		Curve:     curve.Curve{Variant: curve.LinearCurve{Slope: 125}},
	}}
	if err := db.WithTx(ctx, func(tx gorp.Tx) error {
		return scales.NewWriter(tx).CreateMany(ctx, created)
	}); err != nil {
		return uuid.Nil(), err
	}
	return created[0].Key, nil
}

// Set sets the field at path of the scale with key in db.
func Set(
	ctx context.Context,
	db *gorp.DB,
	scales *scale.Service,
	key scale.Key,
	value any,
	path ...string,
) error {
	return db.WithTx(ctx, func(tx gorp.Tx) error {
		return scales.NewWriter(tx).Apply(
			ctx, key, scale.NewSetAction(scale.SetPayload{Path: path, Value: value}),
		)
	})
}
