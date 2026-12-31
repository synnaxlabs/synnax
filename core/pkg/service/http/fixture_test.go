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
	"encoding/json/jsontext"
	"encoding/json/v2"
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
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	payload "github.com/synnaxlabs/x/payload/versions/v0"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

// fixtures is the folder of the files that hold the config, the ICDs, and the
// channels that the Core gives the Driver for each task that a v0.62.1 read task
// becomes. The Driver specs read the same files. numberUUIDs numbers each UUID, and the
// data channels take the keys 1 to n. Set UPDATE_FIXTURES=1 to write them again.
const fixtures = "../../../../driver/http/testdata"

// fixtureChannel is a channel of a fixture, as the Driver spec reads it.
type fixtureChannel struct {
	Key      int            `json:"key"`
	Name     string         `json:"name"`
	DataType telem.DataType `json:"data_type"`
}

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

// oldChannel is a channel of a v0.62.1 task. index is the name of its index channel,
// and empty for an index channel.
type oldChannel struct {
	name  string
	index string
}

// fixtureTask is a task that a v0.62.1 task becomes, and the fixture file of the Driver
// that holds it. It writes the channel named writes.
type fixtureTask struct {
	file        string
	description string
	writes      string
}

// readFixture is a v0.62.1 read task with one endpoint, and the tasks that it becomes
// in the migration.
type readFixture struct {
	tasks    []fixtureTask
	channels []oldChannel
	// endpoint returns the endpoint, whose fields write to chs, which hold the
	// channels in order.
	endpoint func(chs []channel.Channel) v4.ReadEndpoint
}

var _ = Describe("Fixture", func() {
	unixSec := payload.TimeFormatUnixSec
	iso := payload.TimeFormatISO8601
	field := func(
		key string,
		ch channel.Channel,
		dt telem.DataType,
		format *payload.TimeFormat,
	) v4.ReadField {
		return v4.ReadField{
			Key:        key,
			Name:       key,
			Channel:    ch.Key(),
			Pointer:    "/" + key,
			DataType:   dt,
			TimeFormat: format,
		}
	}
	timed := []oldChannel{{name: "time"}, {name: "value", index: "time"}}
	DescribeTable("Should give the Driver the config, the ICDs, and the channels of "+
		"each task that a v0.62.1 read task becomes",
		func(ctx SpecContext, f readFixture) {
			fresh := DeferClose(gorp.Wrap(memkv.New()))
			StartRun(fresh.Run)
			MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: fresh}))
			statuses := MustOpen(
				status.OpenService(ctx, status.ServiceConfig{DB: fresh}),
			)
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
				Scale: MustOpen(
					scale.OpenService(ctx, scale.ServiceConfig{DB: fresh}),
				),
			}))
			secrets := secrettestutil.OpenService(ctx, fresh)
			certs := MustOpen(certificate.OpenService(ctx, certificate.ServiceConfig{
				DB:      fresh,
				Secret:  secrets,
				Status:  statuses,
				Rack:    secrettestutil.CoreRack,
				HostKey: node.Identity.HostKey,
			}))
			chs := make([]channel.Channel, len(f.channels))
			created := make(map[string]channel.Channel, len(f.channels))
			written := make(map[string]fixtureChannel, len(f.channels))
			for i, c := range f.channels {
				ch := channel.Channel{
					Handle:     channeltestutil.UniqueChannelName(),
					DataType: telem.TimestampT,
				}
				if c.index != "" {
					ch.DataType = telem.Float64T
					written[c.name] = fixtureChannel{
						Key:      len(written) + 1,
						Name:     c.name,
						DataType: ch.DataType,
					}
				}
				channeltestutil.Create(ctx, fresh, channels, &ch)
				chs[i], created[c.name] = ch, ch
				if c.index == "" {
					continue
				}
				Expect(fresh.WithTx(ctx, func(tx gorp.Tx) error {
					channeltestutil.StageIndexFacts(
						ctx, tx, created[c.index].Key(), ch.Key(),
					)
					return nil
				})).To(Succeed())
			}
			old := v4.ReadConfig{
				Key:       uuid.MustParse("6b2f1c4e-8a3d-4f5b-9c7e-1d2a3b4c5e6f"),
				Rate:      1,
				Endpoints: []v4.ReadEndpoint{f.endpoint(chs)},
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
			devices := MustOpen(device.OpenService(ctx, device.ServiceConfig{
				DB: fresh, Status: statuses,
			}))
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
			keys := []uuid.UUID{old.Key}
			split := func(
				_ context.Context,
				_ gorp.Tx,
				_ uuid.UUID,
				n int,
			) ([]uuid.UUID, error) {
				for range n {
					keys = append(keys, uuid.New())
				}
				return keys[1:], nil
			}
			Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
				Instrumentation: alamos.New("test"),
				DB:              fresh,
				Namespace:       "Composition",
				Migrations: []gorp.Migration{
					svc.ICDMigration(names, split, devices),
				},
			})).To(Succeed())
			Expect(keys).To(HaveLen(len(f.tasks)))
			for i, task := range f.tasks {
				got := MustSucceed(svc.Read.Read(ctx, fresh, keys[i]))
				Expect(svc.Read.Check(ctx, fresh, keys[i])).To(Succeed())
				MustSucceed(svc.Read.Prepare(ctx, fresh, keys[i], "Plant status", got))
				var cfg http.ReadConfig
				Expect(got.Unmarshal(&cfg)).To(Succeed())
				Expect(cfg.Endpoints).To(HaveLen(1))
				ch := written[task.writes]
				messages := cfg.Endpoints[0].Messages
				Expect(messages).To(HaveLen(1))
				Expect(messages[0].Bindings).To(HaveExactElements(
					HaveField("Channel", created[task.writes].Key()),
				))
				messages[0].Bindings[0].Channel = channel.Key(ch.Key)
				var ic icd.ICD
				Expect(icds.NewRetrieve().
					Where(icd.MatchKeys(*cfg.Endpoints[0].ICD)).
					Entry(&ic).
					Exec(ctx, fresh)).To(Succeed())
				out := append(numberUUIDs(MustSucceed(json.Marshal(
					map[string]any{
						"description": task.description,
						"config":      cfg,
						"icds":        []icd.ICD{ic},
						"channels":    []fixtureChannel{ch},
					},
					jsontext.WithIndent("  "),
					json.Deterministic(true),
				))), '\n')
				if os.Getenv("UPDATE_FIXTURES") == "1" {
					Expect(os.WriteFile(
						filepath.Join(fixtures, task.file), out, 0o644,
					)).To(Succeed())
					continue
				}
				Expect(out).To(MatchJSON(
					MustSucceed(fs.ReadFile(os.DirFS(fixtures), task.file)),
				))
			}
		},
		Entry("whose endpoint has two time fields on two index channels",
			readFixture{
				tasks: []fixtureTask{
					{
						file: "v4_two_time_fields.json",
						description: "An HTTP v4 read task of v0.62.1 whose endpoint " +
							"has two time fields on two index channels, after the " +
							"upgrade: this task reads the field that sent times.",
						writes: "pressure",
					},
					{
						file: "v4_two_time_fields_second.json",
						description: "The task that the upgrade creates beside the " +
							"HTTP v4 read task of v0.62.1 in v4_two_time_fields.json: " +
							"it reads the field that received times.",
						writes: "temperature",
					},
				},
				channels: []oldChannel{
					{name: "sent_time"},
					{name: "pressure", index: "sent_time"},
					{name: "received_time"},
					{name: "temperature", index: "received_time"},
				},
				endpoint: func(chs []channel.Channel) v4.ReadEndpoint {
					return v4.ReadEndpoint{
						Key:    "status",
						Method: v4.MethodGet,
						Path:   "/api/status",
						Index:  "sent",
						Fields: []v4.ReadField{
							field("sent", chs[0], telem.TimestampT, &unixSec),
							field("pressure", chs[1], telem.Float64T, nil),
							field("received", chs[2], telem.TimestampT, &iso),
							field("temperature", chs[3], telem.Float64T, nil),
						},
					}
				},
			},
		),
		Entry("that posts a JSON body with a header and a query parameter",
			readFixture{
				tasks: []fixtureTask{
					{
						file: "v4_post_json_body.json",
						description: "An HTTP v4 read task of v0.62.1 that posts a JSON body " +
							"with a header and a query parameter, after the migration: the " +
							"request message holds the body as JSON fields with their " +
							"values as defaults, and the header and the query parameter as " +
							"parameters with string values.",
						writes: "value",
					},
				},
				channels: timed,
				endpoint: func(chs []channel.Channel) v4.ReadEndpoint {
					return v4.ReadEndpoint{
						Key:         "query",
						Method:      v4.MethodPost,
						Path:        "/api/query",
						Headers:     []v4.Header{{Name: "X-Unit", Value: "bar"}},
						QueryParams: []v4.QueryParam{{Parameter: "units", Value: "si"}},
						Body:        `{"sensor":"pump 1","window":5,"raw":false}`,
						Index:       "time",
						Fields: []v4.ReadField{
							field("time", chs[0], telem.TimestampT, &unixSec),
							field("value", chs[1], telem.Float64T, nil),
						},
					}
				},
			},
		),
		Entry("that posts a text body",
			readFixture{
				tasks: []fixtureTask{{
					file: "v4_post_text_body.json",
					description: "An HTTP v4 read task of v0.62.1 that posts a text " +
						"body, after the migration: the request message holds the body " +
						"as the prefix of a text payload, with a Content-Type header " +
						"parameter whose default is application/json, as v0.62.1 sent " +
						"it.",
					writes: "value",
				}},
				channels: timed,
				endpoint: func(chs []channel.Channel) v4.ReadEndpoint {
					return v4.ReadEndpoint{
						Key:    "measure",
						Method: v4.MethodPost,
						Path:   "/scpi",
						Body:   "MEAS:VOLT? (@1)",
						Index:  "time",
						Fields: []v4.ReadField{
							field("time", chs[0], telem.TimestampT, &unixSec),
							field("value", chs[1], telem.Float64T, nil),
						},
					}
				},
			},
		),
	)
})
