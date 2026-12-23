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
	"io/fs"
	"os"
	"path/filepath"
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
	payload "github.com/synnaxlabs/x/payload/versions/v0"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

// The two time fields fixtures hold the config, the ICD, and the channels that the Core
// gives the Driver for each of the two tasks that a v0.62.1 read task becomes, when its
// one endpoint has two time fields on two index channels. The Driver spec of the tasks
// reads the same files. numberUUIDs numbers each UUID, and the channels take the keys 1
// and 2.
const (
	twoTimeFieldsFixture       = "../../../../driver/http/testdata/v4_two_time_fields.json"
	secondTwoTimeFieldsFixture = "../../../../driver/http/testdata/v4_two_time_fields_second.json"
)

// fixtureChannel is a channel of a fixture, as the Driver spec reads it.
type fixtureChannel struct {
	Key      int            `json:"key"`
	Name     string         `json:"name"`
	DataType telem.DataType `json:"data_type"`
}

var uuidPattern = regexp.MustCompile(
	`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`,
)

// numberUUIDs replaces each UUID in the JSON value b with a UUID that holds the order
// in which it first appears when the members of each object are in the order of their
// names.
func numberUUIDs(b []byte) []byte {
	GinkgoHelper()
	var sorted any
	Expect(json.Unmarshal(b, &sorted)).To(Succeed())
	b = MustSucceed(json.Marshal(sorted))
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
	It("Should give the Driver a config for each time of a v0.62.1 task", func(
		ctx SpecContext,
	) {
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
			GinkgoHelper()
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
		pressure := create(telem.Float64T, sent)
		received := create(telem.TimestampT, channel.Channel{})
		temperature := create(telem.Float64T, received)
		unixSec := payload.TimeFormatUnixSec
		iso := payload.TimeFormatISO8601
		old := v4.ReadConfig{
			Key:  uuid.MustParse("6b2f1c4e-8a3d-4f5b-9c7e-1d2a3b4c5e6f"),
			Rate: 1,
			Endpoints: []v4.ReadEndpoint{{
				Key:    "status",
				Method: v4.MethodGet,
				Path:   "/api/status",
				Index:  "sent",
				Fields: []v4.ReadField{
					{
						Key:        "sent",
						Name:       "sent",
						Channel:    sent.Key(),
						Pointer:    "/sent",
						DataType:   telem.TimestampT,
						TimeFormat: &unixSec,
					},
					{
						Key:      "pressure",
						Name:     "pressure",
						Channel:  pressure.Key(),
						Pointer:  "/pressure",
						DataType: telem.Float64T,
					},
					{
						Key:        "received",
						Name:       "received",
						Channel:    received.Key(),
						Pointer:    "/received",
						DataType:   telem.TimestampT,
						TimeFormat: &iso,
					},
					{
						Key:      "temperature",
						Name:     "temperature",
						Channel:  temperature.Key(),
						Pointer:  "/temperature",
						DataType: telem.Float64T,
					},
				},
			}},
		}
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
			return map[uuid.UUID]string{old.Key: "Plant status"}, nil
		}
		second := uuid.New()
		split := func(
			context.Context,
			gorp.Tx,
			uuid.UUID,
			int,
		) ([]uuid.UUID, error) {
			return []uuid.UUID{second}, nil
		}
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			Instrumentation: alamos.New("test"),
			DB:              fresh,
			Namespace:       "Composition",
			Migrations:      []gorp.Migration{svc.ICDMigration(names, split)},
		})).To(Succeed())
		// expectFixture expects the task with key to read ch, the channel with key
		// number in the fixture at path.
		expectFixture := func(
			path, description string,
			key uuid.UUID,
			ch channel.Channel,
			number int,
			name string,
		) {
			GinkgoHelper()
			got := MustSucceed(svc.Read.Read(ctx, fresh, key))
			MustSucceed(svc.Read.Prepare(ctx, fresh, key, "Plant status", got))
			var cfg http.ReadConfig
			Expect(got.Unmarshal(&cfg)).To(Succeed())
			Expect(cfg.Endpoints).To(HaveLen(1))
			messages := cfg.Endpoints[0].Messages
			Expect(messages).To(HaveLen(1))
			Expect(messages[0].Bindings).To(HaveExactElements(
				HaveField("Channel", ch.Key()),
			))
			messages[0].Bindings[0].Channel = channel.Key(number)
			var ic icd.ICD
			Expect(icds.NewRetrieve().
				Where(icd.MatchKeys(*cfg.Endpoints[0].ICD)).
				Entry(&ic).
				Exec(ctx, fresh)).To(Succeed())
			out := MustSucceed(json.Marshal(map[string]any{
				"description": description,
				"config":      cfg,
				"icds":        []icd.ICD{ic},
				"channels": []fixtureChannel{
					{Key: number, Name: name, DataType: telem.Float64T},
				},
			}))
			want := MustSucceed(fs.ReadFile(
				os.DirFS(filepath.Dir(path)), filepath.Base(path),
			))
			Expect(numberUUIDs(out)).To(MatchJSON(want))
		}
		expectFixture(
			twoTimeFieldsFixture,
			"An HTTP v4 read task of v0.62.1 whose endpoint has two time fields on two "+
				"index channels, after the upgrade: this task reads the field that sent "+
				"times.",
			old.Key,
			pressure,
			1,
			"pressure",
		)
		expectFixture(
			secondTwoTimeFieldsFixture,
			"The task that the upgrade creates beside the HTTP v4 read task of v0.62.1 in "+
				"v4_two_time_fields.json: it reads the field that received times.",
			second,
			temperature,
			2,
			"temperature",
		)
	})
})
