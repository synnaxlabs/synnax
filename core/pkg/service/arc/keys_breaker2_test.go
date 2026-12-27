// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc_test

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

// deployMarker marks the context of the compile that hands a Driver its program.
type deployMarker struct{}

var _ = Describe("Compile keys breaker 2", Ordered, ContinueOnFailure, func() {
	var in, out, other channel.Channel
	createArc := func(ctx SpecContext, b arc.Base) arc.Arc {
		GinkgoHelper()
		return createDeleted(ctx, newAutomation(b))
	}
	textBase := func(name, raw string) arc.Base {
		return arc.Base{
			Name:   name,
			Source: arc.Source{Variant: arc.TextSource{Text: text.Text{Raw: raw}}},
		}
	}
	retrieveArc := func(ctx context.Context, key arc.Key) arc.Arc {
		GinkgoHelper()
		var a arc.Arc
		Expect(svc.NewRetrieve().
			Where(arc.MatchKeys(key)).
			Entry(&a).
			Exec(ctx, db)).To(Succeed())
		return a
	}
	lists := func(ctx context.Context, key arc.Key) func() [2][]channel.Key {
		return func() [2][]channel.Key {
			b := retrieveArc(ctx, key).Base()
			return [2][]channel.Key{b.Reads, b.Writes}
		}
	}
	var editor uint32 = 9000
	// overwrite replaces the text of the Arc with key by raw.
	overwrite := func(ctx context.Context, key arc.Key, raw string) {
		GinkgoHelper()
		editor++
		replaceText(ctx, retrieveArc(ctx, key).Base(), editor, "kb2", raw)
	}

	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		in = newChannel(ctx, "kb2_in")
		out = newChannel(ctx, "kb2_out")
		other = newChannel(ctx, "kb2_other")
	})

	It("Should name the task of a deployed graph as a use of the channels that its "+
		"nodes read and write", func(ctx SpecContext) {
		key := createArc(ctx, pipeBase("kb2_graph", in.Key(), out.Key())).Base().Key
		tk := deploy(ctx, key)
		run(ctx, tk)
		drifted := gorp.NewTarget(arc.DriftTable, tk)
		Expect(uses(ctx, in)).To(ConsistOf(arcTarget(key), drifted))
		Expect(uses(ctx, out)).To(ConsistOf(arcTarget(key), drifted))
	})

	It("Should keep the task as a use of the channel that its running graph reads "+
		"after an edit moves the node to another channel", func(ctx SpecContext) {
		key := createArc(ctx, pipeBase("kb2_graph_edit", in.Key(), out.Key())).
			Base().Key
		tk := deploy(ctx, key)
		run(ctx, tk)
		first := retrieveTask(ctx, db, tk).ConfigHash
		Expect(dispatch(ctx, key, "kb2", []arc.Action{
			arc.NewSetNodeInputsAction(arc.SetNodeInputsPayload{
				Key:    "source",
				Inputs: msgpack.EncodedJSON{"channel": float64(other.Key())},
			}),
		})).To(Succeed())
		// The resync of the edit gives the task a new config. The Driver still runs the
		// program that reads kb2_in.
		Eventually(func() string { return retrieveTask(ctx, db, tk).ConfigHash }).
			ShouldNot(Equal(first))
		Expect(uses(ctx, in)).To(ContainElement(gorp.NewTarget(arc.DriftTable, tk)))
	})

	It("Should hold the channels of the Arc's text after an edit and its resync "+
		"land while a Driver takes the older program", func(ctx SpecContext) {
		key := createArc(ctx, textBase("kb2_race", "kb2_in * 2.0 -> kb2_out")).
			Base().Key
		Eventually(lists(ctx, key)).Should(Equal(want(in, out)))
		racing := openService(
			ctx,
			compileThen(func(ctx context.Context, a arc.AutomationArc) {
				if ctx.Value(deployMarker{}) == nil {
					return
				}
				// A user edits the Arc after this compile read it, and the resync of
				// the edit stores its lists before the deploy records its own.
				overwrite(ctx, key, "kb2_other * 2.0 -> kb2_out")
				Eventually(lists(ctx, key)).Should(Equal(want(other, out)))
				Consistently(lists(ctx, key), 300*time.Millisecond).
					Should(Equal(want(other, out)))
			}),
		)
		deployCtx := context.WithValue(ctx, deployMarker{}, true)
		MustSucceed(racing.DeployProgram(deployCtx, key, testRack.Key))
		// The Arc's text reads kb2_other, and no compile of that text is pending.
		Consistently(lists(ctx, key), 500*time.Millisecond).
			Should(Equal(want(other, out)))
		Expect(uses(ctx, in)).ToNot(ContainElement(arcTarget(key)))
	})
})
