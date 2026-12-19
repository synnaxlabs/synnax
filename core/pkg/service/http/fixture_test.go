// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package http_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/http"
	v3 "github.com/synnaxlabs/synnax/pkg/service/http/versions/v3"
	v4 "github.com/synnaxlabs/synnax/pkg/service/http/versions/v4"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/encoding/msgpack"
	payload "github.com/synnaxlabs/x/payload/versions/v0"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

// twoTimeFieldsFixture holds the config and the ICD that the Core gives the Driver for
// a v0.62.1 read task whose one endpoint has two time fields on two index channels. The
// Driver spec of the task reads the same file. Each UUID is numbered in the order it
// first appears, and channels 1 to 4 stand for the index channel of sent, its data
// channel temp, the index channel of received, and its data channel level. The Driver
// puts its own channels and server in place of them.
const twoTimeFieldsFixture = "../../../../driver/http/testdata/v0_62_two_time_fields.json"

var uuidPattern = regexp.MustCompile(
	`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`,
)

// numberUUIDs replaces each UUID in b with a UUID that holds the order in which it
// first appears.
func numberUUIDs(b []byte) []byte {
	numbers := make(map[string]string)
	return uuidPattern.ReplaceAllFunc(b, func(u []byte) []byte {
		n, ok := numbers[string(u)]
		if !ok {
			n = fmt.Sprintf("00000000-0000-0000-0000-%012d", len(numbers)+1)
			numbers[string(u)] = n
		}
		return []byte(n)
	})
}

var _ = Describe("Fixture", func() {
	It("Should give the Driver the config and the ICD of the fixture for a v0.62.1 "+
		"task with two time fields on two index channels", func(ctx SpecContext) {
		fresh := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(fresh.Run)
		MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: fresh}))
		statuses := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: fresh}))
		channels := MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
			Channel: node.Channel,
			TS:      node.Storage.TS,
			DB:      fresh,
			HostKey: node.Identity.HostKey,
			Status:  statuses,
			Group:   channeltestutil.OpenGroups(ctx, fresh),
			Framer:  node.Framer,
		}))
		enumerations := MustOpen(enumeration.OpenService(
			ctx,
			enumeration.ServiceConfig{DB: fresh},
		))
		icds := MustOpen(icd.OpenService(ctx, icd.ServiceConfig{
			DB:          fresh,
			ImEx:        imex.NewService(),
			Enumeration: enumerations,
		}))
		secrets := secrettestutil.OpenService(ctx, fresh)
		certs := MustOpen(certificate.OpenService(ctx, certificate.ServiceConfig{
			DB:      fresh,
			Secret:  secrets,
			Status:  statuses,
			Rack:    secrettestutil.CoreRack,
			HostKey: node.Identity.HostKey,
		}))
		create := func(dt telem.DataType, idx channel.Channel) channel.Channel {
			ch := channel.Channel{
				Name:        channeltestutil.UniqueChannelName(),
				DataType:    dt,
				Leaseholder: node.Identity.HostKey,
				IsIndex:     idx.LocalKey == 0,
				LocalIndex:  idx.LocalKey,
			}
			channeltestutil.Create(ctx, fresh, channels, &ch)
			return ch
		}
		sent := create(telem.TimestampT, channel.Channel{})
		temp := create(telem.Float64T, sent)
		received := create(telem.TimestampT, channel.Channel{})
		level := create(telem.Float64T, received)
		unixSec := payload.TimeFormatUnixSec
		old := v4.ReadConfig{Rate: 1, Endpoints: []v4.ReadEndpoint{{
			Key:    "ep",
			Method: v4.MethodGet,
			Path:   "/status",
			Index:  "sent",
			Fields: []v4.ReadField{
				{
					Key:        "sent",
					Channel:    sent.Key(),
					Pointer:    "/sent",
					DataType:   telem.TimestampT,
					TimeFormat: &unixSec,
				},
				{
					Key:      "temp",
					Channel:  temp.Key(),
					Pointer:  "/temp",
					DataType: telem.Float64T,
				},
				{
					Key:        "received",
					Channel:    received.Key(),
					Pointer:    "/received",
					DataType:   telem.TimestampT,
					TimeFormat: &unixSec,
				},
				{
					Key:      "level",
					Channel:  level.Key(),
					Pointer:  "/level",
					DataType: telem.Float64T,
				},
			},
		}}}
		old.Key = uuid.MustParse("6b2f1c4e-8a3d-4f5b-9c7e-1d2a3b4c5e6f")
		// v0.62.1 stored its records at v4, with these migrations run.
		stored := MustSucceed(gorp.OpenTable(ctx, gorp.TableConfig[
			uuid.UUID,
			*v4.ReadConfig,
		]{
			DB:   fresh,
			Name: config.TableName("http_read"),
			Migrations: []gorp.Migration{
				v3.Migration,
				v4.Migration,
				gorp.DanglingMigration("v61_dangling_references"),
			},
		}))
		Expect(gorp.NewCreate[uuid.UUID, *v4.ReadConfig]().
			Entry(&old).
			Exec(ctx, fresh)).To(Succeed())
		Expect(stored.Close()).To(Succeed())
		svc := MustOpen(http.OpenService(ctx, http.ServiceConfig{
			DB:          fresh,
			Channel:     channels,
			ICD:         icds,
			Enumeration: enumerations,
			Status:      statuses,
			Secret:      secrets,
			Certificate: certs,
		}))
		names := func(
			context.Context,
			gorp.Tx,
			[]uuid.UUID,
		) (map[uuid.UUID]string, error) {
			return map[uuid.UUID]string{old.Key: "Tank farm"}, nil
		}
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			Instrumentation: alamos.New("test"),
			DB:              fresh,
			Namespace:       "Composition",
			Migrations:      []gorp.Migration{svc.ICDMigration(names)},
		})).To(Succeed())
		got := MustSucceed(svc.Read.Read(ctx, fresh, old.Key))
		MustSucceed(svc.Read.Prepare(ctx, fresh, old.Key, "Tank farm", got))
		endpoints := got["endpoints"].([]any)
		Expect(endpoints).To(HaveLen(1))
		messages := endpoints[0].(map[string]any)["messages"].([]any)
		Expect(messages).To(HaveLen(1))
		bindings := messages[0].(map[string]any)["bindings"].([]any)
		for i, ch := range []channel.Channel{sent, temp, received, level} {
			b := bindings[i].(map[string]any)
			Expect(b["channel"]).To(BeEquivalentTo(ch.Key()))
			b["channel"] = i + 1
		}
		icdKey := uuid.MustParse(fmt.Sprint(endpoints[0].(map[string]any)["icd"]))
		var ic icd.ICD
		Expect(icds.NewRetrieve().
			Where(icd.MatchKeys(icdKey)).
			Entry(&ic).
			Exec(ctx, fresh)).To(Succeed())
		out := MustSucceed(json.Marshal(map[string]any{
			"config": msgpack.EncodedJSON(got),
			"icd":    ic,
		}))
		want := MustSucceed(os.ReadFile(twoTimeFieldsFixture))
		Expect(numberUUIDs(out)).To(MatchJSON(want))
	})
})
