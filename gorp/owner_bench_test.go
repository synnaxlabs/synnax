// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package gorp_test

import (
	"fmt"
	"slices"
	"strconv"
	"testing"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/errors"
)

// ownerBench is a store of two projects, with a folder of channels and a view in the
// first one. The Project of a channel is its folder.
type ownerBench struct {
	db       *gorp.DB
	folders  *gorp.Table[string, *ownTask]
	views    *gorp.Table[string, *ownView]
	channels []string
}

// openOwnerTable opens the table that cfg sets and closes it when b ends.
func openOwnerTable[K gorp.Key, E gorp.Entry[K]](
	b *testing.B,
	cfg gorp.TableConfig[K, E],
) *gorp.Table[K, E] {
	b.Helper()
	t, err := gorp.OpenTable(b.Context(), cfg)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() {
		if err := t.Close(); err != nil {
			b.Error(err)
		}
	})
	return t
}

// openOwnerBench opens an ownerBench whose folder holds 2*n channels. The projects own
// their records when owned is true.
func openOwnerBench(b *testing.B, n int, owned bool) ownerBench {
	b.Helper()
	db := openBenchDB(b)
	projects := openOwnerTable(b, gorp.TableConfig[string, *ownProject]{
		DB: db, Name: "project",
	})
	folders := openOwnerTable(b, gorp.TableConfig[string, *ownTask]{
		DB:   db,
		Name: "folder",
		References: []gorp.Reference[string, *ownTask]{placedIn(
			"project", "project", owned, func(f *ownTask) string { return f.Project },
		)},
	})
	channels := openOwnerTable(b, gorp.TableConfig[string, *ownChannel]{
		DB:   db,
		Name: "channel",
		References: []gorp.Reference[string, *ownChannel]{placedIn(
			"folder", "folder", owned, func(c *ownChannel) string { return c.Project },
		)},
	})
	views := openOwnerTable(b, gorp.TableConfig[string, *ownView]{
		DB:   db,
		Name: "view",
		References: []gorp.Reference[string, *ownView]{
			placedIn("project", "project", owned, func(v *ownView) string {
				return v.Project
			}),
			gorp.NewKeyReference(gorp.KeyReferenceConfig[string, *ownView, string]{
				Name:     "channels",
				Table:    "channel",
				OnDelete: gorp.Restrict,
				Kind:     gorp.Use,
				Targets:  func(v *ownView) []string { return v.Channels },
			}),
		},
	})
	keys := make([]string, 2*n)
	entries := make([]*ownChannel, 2*n)
	for i := range entries {
		keys[i] = strconv.Itoa(i)
		entries[i] = &ownChannel{Key: keys[i], Project: "pressure"}
	}
	ctx := b.Context()
	if err := errors.Join(
		projects.NewCreate().
			Entries(&[]*ownProject{{Key: "stand_3"}, {Key: "stand_4"}}).
			Exec(ctx, db),
		folders.NewCreate().
			Entry(&ownTask{Key: "pressure", Project: "stand_3"}).
			Exec(ctx, db),
		channels.NewCreate().Entries(&entries).Exec(ctx, db),
	); err != nil {
		b.Fatal(err)
	}
	return ownerBench{db: db, folders: folders, views: views, channels: keys}
}

// BenchmarkOwnerWrite measures an edit of a view that holds n channels: one that keeps
// every channel, one that adds a channel, and one that replaces every channel.
func BenchmarkOwnerWrite(b *testing.B) {
	const n = 500
	for _, edit := range []string{"keep", "add", "replace"} {
		for _, owned := range []bool{false, true} {
			b.Run(fmt.Sprintf("%s/owned=%t", edit, owned), func(b *testing.B) {
				s := openOwnerBench(b, n, owned)
				ctx := b.Context()
				v := &ownView{
					Key:      "overview",
					Project:  "stand_3",
					Channels: slices.Clone(s.channels[:n]),
				}
				if err := s.views.NewCreate().Entry(v).Exec(ctx, s.db); err != nil {
					b.Fatal(err)
				}
				b.ReportAllocs()
				b.ResetTimer()
				for i := range b.N {
					switch edit {
					case "add":
						v.Channels[n-1] = s.channels[n-1+(i+1)%2]
					case "replace":
						from := n * ((i + 1) % 2)
						v.Channels = slices.Clone(s.channels[from : from+n])
					}
					if err := s.views.NewCreate().Entry(v).Exec(ctx, s.db); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

// BenchmarkOwnerMove measures a move of a folder with 2*n channels into the other
// project.
func BenchmarkOwnerMove(b *testing.B) {
	const n = 5_000
	for _, owned := range []bool{false, true} {
		b.Run(fmt.Sprintf("owned=%t", owned), func(b *testing.B) {
			s := openOwnerBench(b, n, owned)
			ctx := b.Context()
			b.ReportAllocs()
			b.ResetTimer()
			for i := range b.N {
				f := &ownTask{Key: "pressure", Project: "stand_4"}
				if i%2 == 1 {
					f.Project = "stand_3"
				}
				if err := s.folders.NewCreate().Entry(f).Exec(ctx, s.db); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
