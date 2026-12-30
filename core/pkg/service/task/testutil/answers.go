// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"context"
	"maps"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

// HearAnswers listens to the statuses of t until the spec ends. The function that it
// returns waits for the status that answers the command with key cmdKey. Call
// HearAnswers before you send the command. A task that works soon writes its own status
// over an answer that is an error, so a spec that reads the stored status can miss it.
func HearAnswers(
	statuses *status.Service,
	t task.Task,
) (answerTo func(ctx context.Context, cmdKey string) task.Status) {
	GinkgoHelper()
	var (
		mu      sync.Mutex
		answers = make(map[string]task.Status)
	)
	DeferCleanup(statuses.Observe().OnChange(func(
		_ context.Context,
		changes gorp.TxReader[status.Key, *status.Status[any]],
	) {
		defer GinkgoRecover()
		for change := range changes {
			stat := change.Value
			if stat == nil || stat.Owner == nil || *stat.Owner != t.ResourceID() {
				continue
			}
			var answer task.Status
			Expect(msgpack.Codec.Decode(
				MustSucceed(msgpack.Codec.Encode(stat)), &answer,
			)).To(Succeed())
			mu.Lock()
			if _, isHeard := answers[answer.Details.Cmd]; !isHeard {
				answers[answer.Details.Cmd] = answer
			}
			mu.Unlock()
		}
	}))
	return func(ctx context.Context, cmdKey string) task.Status {
		GinkgoHelper()
		heard := func() map[string]task.Status {
			mu.Lock()
			defer mu.Unlock()
			return maps.Clone(answers)
		}
		Eventually(heard).WithContext(ctx).WithTimeout(15 * time.Second).
			Should(HaveKey(cmdKey))
		return heard()[cmdKey]
	}
}
