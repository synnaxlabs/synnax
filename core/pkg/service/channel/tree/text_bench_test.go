// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package tree_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel/tree"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// textBench is a Core with text-mode Arcs, the first holders of which name one channel
// in a folder by its path.
type textBench struct {
	layer   *service.Layer
	db      *gorp.DB
	folder  group.Group
	ch      channel.Key
	name    string
	arcs    []arc.Key
	holders int
}

// benchText returns the text of an Arc of about twenty lines that names target once.
func benchText(target string) string {
	var sb strings.Builder
	sb.WriteString("func a() f64 {\n")
	for i := range 20 {
		fmt.Fprintf(&sb, "    v%d := %d.0\n", i, i)
	}
	sb.WriteString("    return v0 + " + target + "\n}\n")
	return sb.String()
}

func openTextBench(b *testing.B, arcs, holders int) *textBench {
	b.Helper()
	gomega.RegisterTestingT(b)
	ctx := b.Context()
	node := testutil.OpenNode(ctx)
	layer, err := svclayer.Open(ctx, node)
	if err != nil {
		b.Fatalf("failed to open the layer: %v", err)
	}
	b.Cleanup(func() {
		if err := errors.Join(layer.Close(ctx), node.Close()); err != nil {
			b.Errorf("failed to close: %v", err)
		}
	})
	t := &textBench{
		layer:   layer,
		db:      node.DB,
		name:    channeltestutil.UniqueChannelName(),
		holders: holders,
		folder: group.Group{
			Name:  channeltestutil.UniqueChannelName(),
			Scope: resource.TypeChannel,
		},
	}
	ch := channel.Channel{Name: t.name, DataType: telem.Float32T, Virtual: true}
	all := make([]arc.Arc, arcs)
	for i := range all {
		target := fmt.Sprintf("other_%d", i)
		if i < holders {
			target = t.folder.Name + "." + t.name
		}
		all[i] = arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
			Name: fmt.Sprintf("bench_%d", i),
			Source: arc.Source{
				Variant: arc.TextSource{Text: text.Text{Raw: benchText(target)}},
			},
		}}}
	}
	if err = t.db.WithTx(ctx, func(tx gorp.Tx) error {
		if err := layer.Group.NewWriter(tx).Create(ctx, &t.folder); err != nil {
			return err
		}
		ch.Group = &t.folder.Key
		if err := layer.Channel.NewWriter(tx).Create(ctx, &ch); err != nil {
			return err
		}
		return layer.Arc.NewWriter(tx).CreateMany(ctx, &all)
	}); err != nil {
		b.Fatalf("failed to create the Arcs: %v", err)
	}
	t.ch = ch.Key()
	t.arcs = make([]arc.Key, len(all))
	for i, a := range all {
		t.arcs[i] = a.Base().Key
	}
	return t
}

// editOthers edits the text of n Arcs that do not name the channel, in one transaction,
// as a person typing in them does.
func (t *textBench) editOthers(b *testing.B, n int) {
	b.Helper()
	ctx := b.Context()
	if err := t.db.WithTx(ctx, func(tx gorp.Tx) error {
		w := t.layer.Arc.NewWriter(tx)
		for _, k := range t.arcs[t.holders : t.holders+n] {
			if err := w.EditText(ctx, k, []text.Edit{{Text: " "}}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		b.Fatalf("failed to edit the Arcs: %v", err)
	}
}

// addMembers creates n more channels in the channel's folder, in one transaction.
func (t *textBench) addMembers(b *testing.B, n int) {
	b.Helper()
	ctx := b.Context()
	if err := t.db.WithTx(ctx, func(tx gorp.Tx) error {
		w := t.layer.Channel.NewWriter(tx)
		for range n {
			ch := channel.Channel{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
				Group:    &t.folder.Key,
			}
			if err := w.Create(ctx, &ch); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		b.Fatalf("failed to create the channels: %v", err)
	}
}

// renameFolder renames the channel's folder with no prepared pass, as a group dispatch
// in a batch does, and edits the holders' text.
func (t *textBench) renameFolder(b *testing.B, name string) {
	b.Helper()
	ctx := b.Context()
	if err := t.db.WithTx(ctx, func(tx gorp.Tx) error {
		return t.layer.Tree.DispatchGroup(
			ctx,
			tx,
			"",
			t.folder.Key,
			nil,
			group.NewSetAction(group.SetPayload{Path: []string{"name"}, Value: name}),
		)
	}); err != nil {
		b.Fatalf("failed to rename the folder: %v", err)
	}
	t.folder.Name = name
}

// rename renames the channel in a transaction of its own, with pass, and edits the
// holders' text.
func (t *textBench) rename(b *testing.B, name string, pass *tree.TextPass) {
	b.Helper()
	ctx := b.Context()
	if err := t.db.WithTx(ctx, func(tx gorp.Tx) error {
		_, err := t.layer.Tree.ApplyRename(
			ctx,
			tx,
			t.ch,
			name,
			pass,
			impact.ApplyOptions{},
		)
		return err
	}); err != nil {
		b.Fatalf("failed to rename: %v", err)
	}
	t.name = name
}

// BenchmarkTextPass measures a channel rename among 500 text-mode Arcs: the prepare
// outside the write lock, and the apply inside it with and without a prepared pass.
// Each apply edits the text of every holder; with no holder, it measures what the pass
// adds to a rename that edits no text.
func BenchmarkTextPass(b *testing.B) {
	for _, holders := range []int{0, 10, 100} {
		b.Run(fmt.Sprintf("holders=%d", holders), func(b *testing.B) {
			t := openTextBench(b, 500, holders)
			b.Run("prepare", func(b *testing.B) {
				b.ReportAllocs()
				name := channeltestutil.UniqueChannelName()
				for b.Loop() {
					if _, err := t.layer.Tree.PrepareRename(
						b.Context(),
						t.ch,
						name,
					); err != nil {
						b.Fatalf("failed to prepare: %v", err)
					}
				}
			})
			b.Run("apply prepared", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					b.StopTimer()
					name := channeltestutil.UniqueChannelName()
					pass, err := t.layer.Tree.PrepareRename(b.Context(), t.ch, name)
					if err != nil {
						b.Fatalf("failed to prepare: %v", err)
					}
					b.StartTimer()
					t.rename(b, name, pass)
				}
			})
			b.Run("apply inline", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					t.rename(b, channeltestutil.UniqueChannelName(), nil)
				}
			})
		})
	}
}

// BenchmarkTextPassAfterEdits measures a folder rename with no prepared pass, as a
// group dispatch in a batch runs it, among 500 text-mode Arcs of which 10 name the
// folder's channel, after 100 edits of other Arcs: with the index as those edits left
// it, and with the index refreshed first, as the batch route does outside the write
// lock.
func BenchmarkTextPassAfterEdits(b *testing.B) {
	for _, refreshed := range []bool{false, true} {
		b.Run(fmt.Sprintf("refreshed=%t", refreshed), func(b *testing.B) {
			t := openTextBench(b, 500, 10)
			b.ReportAllocs()
			for b.Loop() {
				b.StopTimer()
				t.editOthers(b, 100)
				if refreshed {
					if err := t.layer.Tree.Refresh(b.Context()); err != nil {
						b.Fatalf("failed to refresh: %v", err)
					}
				}
				name := channeltestutil.UniqueChannelName()
				b.StartTimer()
				t.renameFolder(b, name)
			}
		})
	}
}

// BenchmarkFolderRename measures a folder rename with no prepared pass among 500
// text-mode Arcs, 10 of which name a channel in the folder, by the count of channels in
// the folder. A folder name that Arc cannot read in a path makes the rename record each
// channel. The first rename to such a name cannot edit the 10 Arcs, so they keep the
// old path, and the measured renames plan no text.
func BenchmarkFolderRename(b *testing.B) {
	spaced := func() string { return "f " + channeltestutil.UniqueChannelName() }
	for _, bc := range []struct {
		channels int
		spaced   bool
	}{{1, false}, {1000, false}, {1000, true}} {
		b.Run(fmt.Sprintf("channels=%d/spaced=%t", bc.channels, bc.spaced), func(
			b *testing.B,
		) {
			t := openTextBench(b, 500, 10)
			t.addMembers(b, bc.channels-1)
			name := channeltestutil.UniqueChannelName
			if bc.spaced {
				name = spaced
				t.renameFolder(b, name())
			}
			b.ReportAllocs()
			for b.Loop() {
				t.renameFolder(b, name())
			}
		})
	}
}
