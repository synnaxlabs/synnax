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
	"fmt"
	"strings"
	"testing"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
)

// BenchmarkSearch measures a channel search as the table grows: an exact name and a
// word that every channel holds, over channels with no description and over channels
// that each have one.
func BenchmarkSearch(b *testing.B) {
	for _, count := range []int{1_000, 10_000} {
		for _, described := range []bool{false, true} {
			env := newBenchEnv(b, count)
			prefix := fmt.Sprintf("channels=%d", count)
			if described {
				describeBenchChannels(b, env)
				prefix += "/described"
			}
			for _, term := range []string{"bench_calc_42", "calc"} {
				b.Run(fmt.Sprintf("%s/term=%s", prefix, term), func(b *testing.B) {
					b.ReportAllocs()
					for range b.N {
						var found []channel.Channel
						if err := env.svc.NewRetrieve().
							Search(term).
							Limit(10).
							Entries(&found).
							Exec(b.Context(), env.db); err != nil {
							b.Fatalf("failed to search: %v", err)
						}
						if len(found) == 0 {
							b.Fatalf("found no channel for %q", term)
						}
					}
				})
			}
			env.close(b)
		}
	}
}

// describeBenchChannels gives each calculated channel of env a description with a word
// that starts with "calc".
func describeBenchChannels(b *testing.B, env *benchEnv) {
	b.Helper()
	var all []channel.Channel
	if err := env.svc.NewRetrieve().
		Entries(&all).
		Exec(b.Context(), env.db); err != nil {
		b.Fatalf("failed to retrieve channels: %v", err)
	}
	if err := env.db.WithTx(b.Context(), func(tx gorp.Tx) error {
		w := env.svc.NewWriter(tx)
		for i, ch := range all {
			if ch.IsIndex || !strings.HasPrefix(ch.Name, "bench_calc_") {
				continue
			}
			if _, err := w.Apply(b.Context(), ch.Key(), channel.NewSetAction(
				channel.SetPayload{
					Path:  []string{"description"},
					Value: fmt.Sprintf("Calculated output of bench sensor %d", i),
				},
			)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		b.Fatalf("failed to describe channels: %v", err)
	}
	var found []channel.Channel
	if err := env.svc.NewRetrieve().
		Search("sensor").
		Limit(1).
		Entries(&found).
		Exec(b.Context(), env.db); err != nil || len(found) == 0 {
		b.Fatalf("found no channel by its description: %v", err)
	}
}
