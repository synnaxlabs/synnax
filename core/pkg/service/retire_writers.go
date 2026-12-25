// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
)

// warnWritten warns of each record of effects that keeps an index of retiring as a
// channel that it writes, such as a schematic with a button. No other channel takes the
// samples that it writes, so the record shows a deleted channel. It leaves out a
// device, which lets go of the channel, as a person edits only its task. It does
// nothing when no
// record writes one.
func (p *retirePass) warnWritten(
	ctx context.Context,
	retiring channel.Keys,
	effects gorp.DeleteEffects,
) error {
	writers := make(map[channel.Key][]string)
	for _, e := range effects.Weak {
		if !writes(e) {
			continue
		}
		key, err := keyOf(e)
		if err != nil {
			return err
		}
		if !slices.Contains(retiring, key) {
			continue
		}
		name, err := p.name(ctx, p.tx, e.Holder)
		if err != nil {
			return err
		}
		writers[key] = append(writers[key], name)
	}
	if len(writers) == 0 {
		return nil
	}
	parts := make([]string, 0, len(writers))
	for _, key := range slices.Sorted(maps.Keys(writers)) {
		path, err := p.path(ctx, key)
		if err != nil {
			return err
		}
		slices.Sort(writers[key])
		parts = append(parts, fmt.Sprintf(
			"`%s`, in %s",
			path,
			strings.Join(slices.Compact(writers[key]), ", "),
		))
	}
	return p.warn(
		ctx,
		"Removed time channels that are still in use",
		"Each channel now has timestamps of its own, so these time channels are gone. "+
			"What writes to one now shows a deleted channel: "+
			strings.Join(parts, "; ")+
			". Choose another channel there.",
	)
}
