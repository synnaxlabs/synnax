// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"context"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestService(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service Layer Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var testSubject = control.Subject{Name: "test_writer"}

// expectSynced expects the stored config hash of the task with key to be the hash of
// what the task uses now.
func expectSynced(
	ctx context.Context,
	snap gorp.Snapshot,
	l *service.Layer,
	key task.Key,
) {
	GinkgoHelper()
	hash := func() string {
		GinkgoHelper()
		var t task.Task
		Expect(l.Task.NewRetrieve().
			Where(task.MatchKeys(key)).
			Entry(&t).
			Exec(ctx, snap)).To(Succeed())
		return t.ConfigHash
	}
	stored := hash()
	Expect(l.Task.SyncConfigs(ctx)).To(Succeed())
	Expect(hash()).To(Equal(stored))
}
