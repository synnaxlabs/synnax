// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v1 holds the frozen version 1 format of a view. Migrations read it to upgrade
// stored views to version 2.
package v1

import (
	"context"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	ontology "github.com/synnaxlabs/synnax/pkg/service/ontology/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	v0 "github.com/synnaxlabs/synnax/pkg/service/view/versions/v0"
	"github.com/synnaxlabs/x/errors"
	"go.uber.org/zap"
)

// Migration lifts stored views to v1. It types the query of every range and status
// view. It deletes every view of another type, and every view whose query does not
// decode into a valid typed query, along with the view's ontology resource and
// relationships.
var Migration = migrate.New(
	"v60_typed_views",
	func(ctx context.Context, tx gorp.Tx, ins alamos.Instrumentation) error {
		var olds []v0.View
		if err := gorp.BindValues(gorp.NewRetrieve[Key, *v0.View](), &olds).
			Exec(ctx, tx); err != nil {
			return err
		}
		var (
			writer  = gorp.WrapWriter[Key, *View](tx)
			deleted []Key
		)
		for _, old := range olds {
			v, err := lift(old)
			if err != nil {
				ins.L.Warn(
					"deleting view that v1 cannot hold",
					zap.Stringer("key", old.Key),
					zap.String("type", old.Type),
					zap.Error(err),
				)
				deleted = append(deleted, old.Key)
				continue
			}
			if err := writer.Set(ctx, &v); err != nil {
				return err
			}
		}
		if len(deleted) == 0 {
			return nil
		}
		if err := writer.Delete(ctx, deleted...); err != nil {
			return err
		}
		ids := make([]resource.ID, len(deleted))
		for i, k := range deleted {
			ids[i] = resource.ID{Type: resource.TypeView, Key: k.String()}
		}
		return ontology.DeleteResources(ctx, tx, ids...)
	},
)

// lift returns an error if v1 has no variant for the view's type or the view's query
// does not decode into a valid query for the variant.
func lift(old v0.View) (View, error) {
	base := Base{Key: old.Key, Name: old.Name}
	switch ViewType(old.Type) {
	case RangeViewType:
		var q RangeQuery
		if err := old.Query.Unmarshal(&q); err != nil {
			return View{}, err
		}
		return View{Variant: RangeView{Base: base, Query: q}}, nil
	case StatusViewType:
		var q StatusQuery
		if err := old.Query.Unmarshal(&q); err != nil {
			return View{}, err
		}
		for _, v := range q.Variants {
			if !v.IsValid() {
				return View{}, errors.Newf("invalid status variant %q", v)
			}
		}
		return View{Variant: StatusView{Base: base, Query: q}}, nil
	default:
		return View{}, errors.Newf("unsupported type %q", old.Type)
	}
}
