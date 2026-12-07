// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package device

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"math"
	"strconv"
	"uuid"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	xuuid "github.com/synnaxlabs/x/uuid"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

const quarantineKVPrefix = "sy_device_quarantine/"

// typedKeyNamespace is the UUIDv5 namespace of TypedKey. It must never change.
var typedKeyNamespace = uuid.MustParse("96d64bd2-0f13-4987-a09a-c58a258a8b6d")

// TypedKey returns the key of the typed row that the legacy device with key moves to.
// It is the UUIDv5 of key in a fixed namespace, so the same legacy key always gives
// the same typed key in every integration.
func TypedKey(key Key) uuid.UUID { return xuuid.NewV5(typedKeyNamespace, key) }

// Quarantine stages the JSON encoding of d under the KV key
// sy_device_quarantine/<key> and logs a warning with reason. It leaves d in place. A
// NaN or infinite float in the properties is staged as the string "NaN", "+Inf", or
// "-Inf".
func Quarantine(
	ctx context.Context,
	tx gorp.Tx,
	ins alamos.Instrumentation,
	d Device,
	reason string,
) error {
	d.Properties = finiteMap(d.Properties)
	b, err := json.Marshal(d, json.Deterministic(true), jsontext.AllowInvalidUTF8(true))
	if err != nil {
		return err
	}
	if err = tx.Set(ctx, []byte(quarantineKVPrefix+d.Key), b); err != nil {
		return err
	}
	ins.L.Warn(
		"quarantined device that cannot move to its typed table",
		zap.String("key", d.Key),
		zap.String("name", d.Name),
		zap.String("make", d.Make),
		zap.String("reason", reason),
	)
	return nil
}

// finite returns v with each NaN or infinite float replaced by its string form, which
// JSON can encode.
func finite(v any) any {
	switch t := v.(type) {
	case float64:
		if math.IsNaN(t) || math.IsInf(t, 0) {
			return strconv.FormatFloat(t, 'g', -1, 64)
		}
	case float32:
		return finite(float64(t))
	case map[string]any:
		return finiteMap(t)
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = finite(e)
		}
		return out
	}
	return v
}

func finiteMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, e := range m {
		out[k] = finite(e)
	}
	return out
}

// CarryStatus copies the variant, message, description, and time of the status of the
// device with key onto the status that owner holds. It does nothing when the device
// holds no status, and returns query.ErrNotFound when owner holds none.
func CarryStatus[D any](
	ctx context.Context,
	tx gorp.Tx,
	statuses *status.Service,
	key Key,
	owner resource.ID,
) error {
	var prev Status
	if err := statuses.NewRetrieve[StatusDetails]().
		Where(status.MatchOwners[StatusDetails](ResourceID(key))).
		Entry(&prev).
		Exec(ctx, tx); err != nil {
		return errors.Skip(err, query.ErrNotFound)
	}
	var next status.Status[D]
	if err := statuses.NewRetrieve[D]().
		Where(status.MatchOwners[D](owner)).
		Entry(&next).
		Exec(ctx, tx); err != nil {
		return err
	}
	next.Variant = prev.Variant
	next.Message = prev.Message
	next.Description = prev.Description
	next.Time = prev.Time
	return statuses.NewWriter(tx).Set(ctx, &next)
}

// KeepGroup returns the group of d when a record of type t that holder holds can sit in
// it, as seen by tx. When it cannot, KeepGroup logs a warning and returns nil, so the
// typed record moves without a group.
func KeepGroup(
	ctx context.Context,
	tx gorp.Tx,
	ins alamos.Instrumentation,
	d Device,
	t resource.Type,
	holder resource.ID,
) (*group.Key, error) {
	err := group.CheckMember(ctx, tx, d.Group, t, &holder)
	if errors.Is(err, validate.ErrValidation) {
		ins.L.Warn(
			"a device left its group because its typed record cannot sit in it",
			zap.String("key", d.Key),
			zap.String("name", d.Name),
			zap.Error(err),
		)
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return d.Group, nil
}
