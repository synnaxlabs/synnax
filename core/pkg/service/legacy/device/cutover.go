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
	"cmp"
	"context"
	"encoding/json/v2"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
	"uuid"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	v2 "github.com/synnaxlabs/synnax/pkg/service/legacy/device/versions/v2"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	xuuid "github.com/synnaxlabs/x/uuid"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// typedKeyNamespace is the UUIDv5 namespace of TypedKey. It must never change.
var typedKeyNamespace = uuid.MustParse("96d64bd2-0f13-4987-a09a-c58a258a8b6d")

// TypedKey returns the key of the typed row that the legacy device with key moves to.
// It is the UUIDv5 of key in a fixed namespace, so the same legacy key always gives
// the same typed key in every integration.
func TypedKey(key Key) uuid.UUID { return xuuid.NewV5(typedKeyNamespace, key) }

// Decode decodes the properties of d into p. It returns an error that wraps
// validate.ErrValidation when they do not decode, or when a text of d is not UTF-8,
// which no typed record can hold. The error holds no value of them, as one can be a
// password.
func Decode[P any](d Device, p *P) error {
	for _, text := range []string{d.Key, d.Name, d.Location, d.Model} {
		if !utf8.ValidString(text) {
			return validate.Errorf("a text of the device is not UTF-8")
		}
	}
	b, err := json.Marshal(d.Properties)
	if err == nil {
		err = json.Unmarshal(b, p)
	}
	if err != nil {
		return validate.Errorf("properties do not decode")
	}
	return nil
}

const replacement = string(utf8.RuneError)

// Report writes a warning status with the name of d. The status has no owner, so it
// stays when d leaves the legacy table. Bytes of its texts that are not UTF-8 become
// replacement characters. A caller must not put a property of d that can be a password
// into message or description.
func Report(
	ctx context.Context,
	tx gorp.Tx,
	statuses *status.Service,
	d Device,
	message, description string,
) error {
	return statuses.NewWriter(tx).Set(ctx, &status.Status[any]{
		Name:        strings.ToValidUTF8(cmp.Or(d.Name, d.Key), replacement),
		Variant:     status.VariantWarning,
		Message:     message,
		Description: strings.ToValidUTF8(description, replacement),
		Time:        telem.Now(),
	})
}

// Drop logs a warning that d cannot move to its typed table and is dropped, with the
// text of reason, and reports it. It leaves d in place. The report has the limit that
// Report sets on its texts.
func Drop(
	ctx context.Context,
	tx gorp.Tx,
	ins alamos.Instrumentation,
	statuses *status.Service,
	d Device,
	reason error,
) error {
	text := errors.MessageWithout(reason, validate.ErrValidation)
	ins.L.Warn(
		"dropped a legacy device that cannot move to its typed table",
		zap.String("key", d.Key),
		zap.String("name", d.Name),
		zap.String("make", d.Make),
		zap.String("reason", text),
	)
	return Report(ctx, tx, statuses, d, "Deleted device in the update", fmt.Sprintf(
		"The update could not move this `%s` device: %s. Add the device again, and "+
			"select it in its tasks. A backup from before the update still holds it.",
		d.Make,
		strings.ReplaceAll(text, "\n", "; "),
	))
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
	var prev v2.Status
	if err := statuses.NewRetrieve[v2.StatusDetails]().
		Where(status.MatchOwners[v2.StatusDetails](Device{Key: key}.ResourceID())).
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

// ReportPorts reports the ports of the legacy device d that a move left out, because
// the device does not have them. It does nothing with no ports.
func ReportPorts(
	ctx context.Context,
	tx gorp.Tx,
	statuses *status.Service,
	d Device,
	ports []string,
) error {
	if len(ports) == 0 {
		return nil
	}
	slices.Sort(ports)
	return Report(ctx, tx, statuses, d, "Removed ports in the update", fmt.Sprintf(
		"This device does not have these ports, so the update left them out: `%s`.",
		strings.Join(slices.Compact(ports), "`, `"),
	))
}
