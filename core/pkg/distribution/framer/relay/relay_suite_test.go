// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package relay_test

import (
	"context"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestRelay(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Distribution Framer Relay Suite", SuiteConfig())
}

var _ = BeforeSuite(func() {
	ShouldNotLeakGoroutines()
})

var _ = ShouldNotLeakGoroutinesPerSpec()

var testSubject = control.Subject{Name: "test_writer"}

// records resolves the channels that it holds.
type records map[channel.Key]channel.Channel

func (r records) Resolve(
	_ context.Context,
	keys channel.Keys,
) (map[channel.Key]channel.Channel, error) {
	found := make(map[channel.Key]channel.Channel, len(keys))
	for _, key := range keys {
		if ch, ok := r[key]; ok {
			found[key] = ch
		}
	}
	return found, nil
}

// openRelay opens a relay whose channels have no unit, unless cfg has a resolver.
func openRelay(cfg relay.Config) *relay.Relay {
	GinkgoHelper()
	return MustSucceed(relay.Open(relay.Config{Resolver: records{}}, cfg))
}
