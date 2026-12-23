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
	"encoding/json/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apiimex "github.com/synnaxlabs/synnax/pkg/api/imex"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/http"
	"github.com/synnaxlabs/synnax/pkg/service/http/server"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/opcua"
	opcuav1 "github.com/synnaxlabs/synnax/pkg/service/opcua/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	taskv4 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v4"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap/zapcore"
)

// timedReadConfig returns the v0.62 HTTP read config of two endpoints. The first has
// two time fields, sent and received, with one value each, and the second has one time
// field. chs holds each index channel before the channel that it times.
func timedReadConfig(chs []channelv1.Channel, autoStart bool) map[string]any {
	stamp := func(name string, ch channelv1.Channel) map[string]any {
		return map[string]any{
			"key":         name,
			"name":        name,
			"pointer":     "/" + name,
			"channel":     ch.Key(),
			"data_type":   "timestamp",
			"time_format": "unix_ms",
		}
	}
	value := func(name string, ch channelv1.Channel) map[string]any {
		return map[string]any{
			"key":       name,
			"name":      name,
			"pointer":   "/" + name,
			"channel":   ch.Key(),
			"data_type": "float32",
		}
	}
	return map[string]any{
		"device":     "weather-api",
		"rate":       2,
		"auto_start": autoStart,
		"endpoints": []any{
			map[string]any{
				"key": "status", "method": "GET", "path": "/status", "index": "sent",
				"fields": []any{
					stamp("sent", chs[0]), value("pressure", chs[1]),
					stamp("received", chs[2]), value("level", chs[3]),
				},
			},
			map[string]any{
				"key": "wind", "method": "GET", "path": "/wind", "index": "at",
				"fields": []any{stamp("at", chs[4]), value("speed", chs[5])},
			},
		},
	}
}

// storeTimedChannels stores the channels of timedReadConfig as v0.62 leaves them.
func storeTimedChannels(ctx context.Context, n testutil.Node) []channelv1.Channel {
	GinkgoHelper()
	names := []string{
		"sent_time", "pressure", "received_time", "level", "wind_time", "speed",
	}
	return storeV062(ctx, n, names, func(cs []channelv1.Channel) {
		for i := 0; i < len(cs); i += 2 {
			cs[i].DataType = telem.TimestampT
			cs[i].IsIndex = true
			cs[i].LocalIndex = cs[i].LocalKey
			cs[i+1].LocalIndex = cs[i].LocalKey
		}
	})
}

// retrieveTasks returns the tasks of l that have the type typ, by name.
func retrieveTasks(
	ctx context.Context,
	n testutil.Node,
	l *service.Layer,
	typ string,
) map[string]task.Task {
	GinkgoHelper()
	var tasks []task.Task
	Expect(l.Task.NewRetrieve().
		Where(task.MatchTypes(typ)).
		Entries(&tasks).
		Exec(ctx, n.DB)).To(Succeed())
	return lo.KeyBy(tasks, func(t task.Task) string { return t.Name })
}

// importFile imports env through tx as the API does, which reads each channel key of a
// file before the importer does.
func importFile(
	ctx context.Context,
	tx gorp.Tx,
	l *service.Layer,
	env imex.Envelope,
) (resource.ID, error) {
	imp := session.NewImport(ctx, l.ImEx, l.Channel, tx, nil)
	write, err := imp.Decode(env, "weather.json")
	if err = errors.Combine(err, imp.Err()); err != nil {
		return resource.ID{}, err
	}
	return write(ctx, tx, imex.ImportOptions{
		Allows: func(access.Action, resource.ID) bool { return true },
	})
}

// importThroughRoute imports env through the import route with params, as a user who
// may do each action to the objects of grants.
func importThroughRoute(
	ctx context.Context,
	n testutil.Node,
	l *service.Layer,
	env imex.Envelope,
	params string,
	grants map[access.Action][]resource.ID,
) resource.ID {
	GinkgoHelper()
	u := CreateUser(ctx, n.DB, l)
	for action, objects := range grants {
		Grant(ctx, n.DB, l, u, []access.Action{action}, objects...)
	}
	fctx := AuthedCtx(ctx, u)
	fctx.Set("params", params)
	svc := MustSucceed(apiimex.NewService(apiimex.ServiceConfig{
		ImEx: l.ImEx, Channel: l.Channel,
	}))
	return MustSucceed(bind.WriteRights(NewBinder(n.DB, l), svc.Import)(fctx, env))
}

// retrieveWarnings returns the warning statuses of l with message.
func retrieveWarnings(
	ctx context.Context,
	n testutil.Node,
	l *service.Layer,
	message string,
) []status.Status[any] {
	GinkgoHelper()
	var all []status.Status[any]
	Expect(l.Status.NewRetrieve[any]().Entries(&all).Exec(ctx, n.DB)).To(Succeed())
	return lo.Filter(all, func(s status.Status[any], _ int) bool {
		return s.Variant == status.VariantWarning && s.Message == message
	})
}

// readChannels returns the channels that each endpoint of the config of t writes, and
// whether a field gives their time.
func readChannels(
	ctx context.Context,
	n testutil.Node,
	l *service.Layer,
	t task.Task,
) (http.ReadConfig, [][]channel.Key) {
	GinkgoHelper()
	var cfg http.ReadConfig
	Expect(
		MustSucceed(l.HTTP.Read.Read(ctx, n.DB, t.Key)).Unmarshal(&cfg),
	).To(Succeed())
	return cfg, lo.Map(cfg.Endpoints, func(
		ep http.ReadEndpoint,
		_ int,
	) []channel.Key {
		Expect(ep.Messages).To(HaveLen(1))
		Expect(ep.Messages[0].Time).ToNot(BeNil())
		keys := make([]channel.Key, len(ep.Messages[0].Bindings))
		for i, b := range ep.Messages[0].Bindings {
			keys[i] = b.Channel
		}
		return keys
	})
}

var _ = Describe("Split of a task with two times", func() {
	const splitMessage = "Split task by time"

	var (
		node    testutil.Node
		rackKey rack.Key
		chs     []channelv1.Channel
	)
	BeforeEach(func(ctx SpecContext) {
		node, rackKey = newLegacyDeviceNode(ctx, device.Device{
			Key:        "weather-api",
			Location:   "api.example.com:8443",
			Make:       "http",
			Model:      "HTTP server",
			Name:       "Weather API",
			Properties: map[string]any{"version": 1, "secure": false},
		})
		chs = storeTimedChannels(ctx, node)
	})

	DescribeTable("Should move the second time of an HTTP endpoint to a new task",
		func(ctx SpecContext, autoStart bool) {
			markTaskChain(ctx, node.DB, "v62_task_drop_snapshot")
			key := uuid.New()
			Expect(gorp.WrapWriter[taskv4.Key, *taskv4.Task](node.DB).Set(
				ctx,
				&taskv4.Task{
					Key:  key,
					Rack: rackKey,
					Name: "Weather",
					Type: "http_read",
				},
			)).To(Succeed())
			Expect(storeReadConfigV4(
				ctx, node.DB, key, timedReadConfig(chs, autoStart),
			)).To(Succeed())
			layer := MustSucceed(svclayer.Open(ctx, node))

			tasks := retrieveTasks(ctx, node, layer, "http_read")
			Expect(tasks).To(HaveLen(2))
			first, second := tasks["Weather"], tasks["Weather (time 2)"]
			Expect(first.Key).To(Equal(key))
			Expect(second.Rack).To(HaveValue(Equal(rackKey)))
			Expect(first.Rack).To(HaveValue(Equal(rackKey)))
			firstCfg, firstReads := readChannels(ctx, node, layer, first)
			secondCfg, secondReads := readChannels(ctx, node, layer, second)
			Expect(firstReads).To(Equal([][]channel.Key{
				{chs[1].Key()}, {chs[5].Key()},
			}))
			Expect(secondReads).To(Equal([][]channel.Key{{chs[3].Key()}}))
			for _, cfg := range []http.ReadConfig{firstCfg, secondCfg} {
				Expect(cfg.Device).
					To(HaveValue(Equal(device.TypedKey("weather-api"))))
				Expect(cfg.Rate).To(Equal(telem.Rate(2)))
				Expect(cfg.AutoStart).To(Equal(autoStart))
			}
			Expect(secondCfg.Endpoints[0].ICD).To(Equal(firstCfg.Endpoints[0].ICD))
			Expect(second.ConfigHash).
				To(Equal(MustSucceed(layer.HTTP.Read.Hash(ctx, node.DB, second.Key))))
			Expect(layer.HTTP.Servers.NewRetrieve().
				Where(server.MatchKeys(device.TypedKey("weather-api"))).
				Exists(ctx, node.DB)).To(BeTrue())
			By("Reporting the new task")
			warnings := retrieveWarnings(ctx, node, layer, splitMessage)
			Expect(warnings).To(HaveLen(1))
			Expect(warnings[0].Name).To(Equal("Weather"))
			Expect(warnings[0].Description).
				To(ContainSubstring(`the new task "Weather (time 2)"`))
			By("Reporting that the new task can start")
			var stat task.Status
			Expect(layer.Status.NewRetrieve[task.StatusDetails]().
				Where(status.MatchOwners[task.StatusDetails](second.ResourceID())).
				Entry(&stat).
				Exec(ctx, node.DB)).To(Succeed())
			Expect(stat.Variant).To(Equal(status.VariantDisabled), stat.Description)

			By("Changing nothing at a second start")
			Expect(layer.Close(ctx)).To(Succeed())
			layer = MustOpenContext(svclayer.Open(ctx, node))
			Expect(retrieveTasks(ctx, node, layer, "http_read")).To(Equal(tasks))
			again, _ := readChannels(ctx, node, layer, second)
			Expect(again).To(Equal(secondCfg))
			Expect(retrieveWarnings(ctx, node, layer, splitMessage)).To(HaveLen(1))
		},
		Entry("of a task that a person starts", false),
		Entry("of a task that starts with the Driver", true),
	)

	It("Should move the second time of an OPC UA read to a new task", func(
		ctx SpecContext,
	) {
		markTaskChain(ctx, node.DB, "v62_task_drop_snapshot")
		key := uuid.New()
		Expect(gorp.WrapWriter[taskv4.Key, *taskv4.Task](node.DB).Set(
			ctx,
			&taskv4.Task{Key: key, Rack: rackKey, Name: "Press", Type: "opc_read"},
		)).To(Succeed())
		var old opcuav1.ReadConfig
		old.Key = key
		old.SampleRate, old.StreamRate, old.ArraySize = 50, 25, 1
		for i, name := range []string{"T1", "v1", "T2", "v2"} {
			var c opcuav1.ReadChannel
			c.Key, c.NodeID = name, "ns=2;s="+name
			c.Channel = chs[i].Key()
			c.IsIndex = i%2 == 0
			old.Channels = append(old.Channels, c)
		}
		Expect(gorp.WrapWriter[uuid.UUID, *opcuav1.ReadConfig](node.DB).
			Set(ctx, &old)).To(Succeed())
		layer := MustSucceed(svclayer.Open(ctx, node))
		// read returns the time node of the config of t, and the channels it writes.
		read := func(l *service.Layer, t task.Task) (string, []channel.Key) {
			GinkgoHelper()
			var cfg opcua.ReadConfig
			Expect(
				MustSucceed(l.OPCUA.Read.Read(ctx, node.DB, t.Key)).Unmarshal(&cfg),
			).To(Succeed())
			Expect(cfg.Time).ToNot(BeNil())
			return cfg.Time.NodeID, lo.Map(cfg.Channels, func(
				ch opcua.ReadChannel,
				_ int,
			) channel.Key {
				return ch.Channel
			})
		}
		expectSplit := func(l *service.Layer) map[string]task.Task {
			GinkgoHelper()
			tasks := retrieveTasks(ctx, node, l, "opc_read")
			Expect(tasks).To(HaveLen(2))
			first, second := tasks["Press"], tasks["Press (time 2)"]
			Expect(first.Key).To(Equal(key))
			Expect(second.Rack).To(HaveValue(Equal(rackKey)))
			at, writes := read(l, first)
			Expect(at).To(Equal("ns=2;s=T1"))
			Expect(writes).To(Equal([]channel.Key{chs[1].Key()}))
			at, writes = read(l, second)
			Expect(at).To(Equal("ns=2;s=T2"))
			Expect(writes).To(Equal([]channel.Key{chs[3].Key()}))
			warnings := retrieveWarnings(ctx, node, l, splitMessage)
			Expect(warnings).To(HaveLen(1))
			Expect(warnings[0].Name).To(Equal("Press"))
			Expect(warnings[0].Description).
				To(ContainSubstring(`the new task "Press (time 2)"`))
			return tasks
		}
		tasks := expectSplit(layer)
		By("Changing nothing at a second start")
		Expect(layer.Close(ctx)).To(Succeed())
		Expect(expectSplit(MustOpenContext(svclayer.Open(ctx, node)))).To(Equal(tasks))
	})

	// weatherFile returns a v0.62 file of an HTTP task with two times on one endpoint.
	weatherFile := func() (env imex.Envelope) {
		GinkgoHelper()
		cfg := timedReadConfig(chs, false)
		delete(cfg, "device")
		Expect(json.Unmarshal(MustSucceed(json.Marshal(lo.Assign(
			map[string]any{"version": 4, "type": "http_read", "name": "Weather"},
			cfg,
		))), &env)).To(Succeed())
		return env
	}
	// pressFile returns a v0.62 file of an OPC UA task with two time nodes.
	pressFile := func() (env imex.Envelope) {
		GinkgoHelper()
		entries := make([]any, 4)
		for i, name := range []string{"T1", "v1", "T2", "v2"} {
			entries[i] = map[string]any{
				"key": name, "node_id": "ns=2;s=" + name, "channel": chs[i].Key(),
				"is_index": i%2 == 0,
			}
		}
		Expect(json.Unmarshal(MustSucceed(json.Marshal(map[string]any{
			"version": 2, "type": "opc_read", "name": "Press", "sample_rate": 50,
			"stream_rate": 25, "sampling": map[string]any{"type": "unary"},
			"channels": entries,
		})), &env)).To(Succeed())
		return env
	}

	DescribeTable("Should import a task and log its warning for a person who may "+
		"create no status",
		func(
			ctx SpecContext,
			file func(context.Context, *service.Layer) imex.Envelope,
			typ, name, message string,
		) {
			ins, logs := ObservedInstrumentation(zapcore.WarnLevel)
			layer := MustOpenContext(svclayer.Open(
				ctx, node, service.LayerConfig{Instrumentation: ins},
			))
			records := []resource.ID{
				{Type: resource.TypeTask},
				{Type: resource.TypeICD},
				{Type: resource.TypeEnumeration},
			}
			importThroughRoute(
				ctx, node, layer, file(ctx, layer), `{"filename":"file.json"}`,
				map[access.Action][]resource.ID{
					access.ActionCreate: records,
					access.ActionRetrieve: append(
						records, resource.ID{Type: resource.TypeChannel},
					),
				},
			)
			Expect(retrieveTasks(ctx, node, layer, typ)).To(HaveKey(name))
			Expect(retrieveWarnings(ctx, node, layer, message)).To(BeEmpty())
			Expect(logs.FilterMessage(message).All()).To(HaveExactElements(
				HaveField("ContextMap()", HaveKeyWithValue("name", name)),
			))
		},
		Entry("over HTTP", func(context.Context, *service.Layer) imex.Envelope {
			return weatherFile()
		}, "http_read", "Weather", "Imported a task without some of its fields"),
		Entry("over HTTP, from a file of this version that holds inline fields", func(
			ctx context.Context, l *service.Layer,
		) (env imex.Envelope) {
			GinkgoHelper()
			cfg := timedReadConfig(chs, false)
			delete(cfg, "device")
			data := MustSucceed(MustSucceed(l.HTTP.Read.Decode(ctx, 4, cfg)).
				Normalize(ctx, node.DB))
			Expect(data).To(HaveKey("inline"))
			Expect(json.Unmarshal(MustSucceed(json.Marshal(lo.Assign(
				map[string]any(data), map[string]any{
					"version": l.HTTP.Read.Version(), "type": "http_read",
					"name": "Weather",
				},
			))), &env)).To(Succeed())
			return env
		}, "http_read", "Weather", "Imported a task without some of its fields"),
		Entry("over OPC UA", func(context.Context, *service.Layer) imex.Envelope {
			return pressFile()
		}, "opc_read", "Press", "Imported a task with some channels disabled"),
	)

	DescribeTable(
		"Should import one task and name each field that it does not read",
		func(
			ctx SpecContext,
			starts int,
		) {
			for range starts - 1 {
				Expect(MustSucceed(svclayer.Open(ctx, node)).Close(ctx)).To(Succeed())
			}
			layer := MustOpenContext(svclayer.Open(ctx, node))
			env := weatherFile()
			var id resource.ID
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) (err error) {
				id, err = importFile(ctx, tx, layer, env)
				return err
			})).To(Succeed())
			tasks := retrieveTasks(ctx, node, layer, "http_read")
			Expect(tasks).To(HaveLen(1))
			Expect(tasks["Weather"].Key.String()).To(Equal(id.Key))
			_, reads := readChannels(ctx, node, layer, tasks["Weather"])
			Expect(reads).To(Equal([][]channel.Key{{chs[1].Key()}, {chs[5].Key()}}))
			warnings := retrieveWarnings(
				ctx, node, layer, "Imported a task without some of its fields",
			)
			Expect(warnings).To(HaveLen(1))
			Expect(warnings[0].Name).To(Equal("Weather"))
			Expect(warnings[0].Description).
				To(ContainSubstring(
					`"received" of endpoint GET /status, "level" of endpoint GET /status.`,
				))
		},
		Entry("after the upgrade", 1),
		Entry("after a second start, with no sample in any channel", 2),
	)

	DescribeTable("Should import a request with no channel for a removed time", func(
		ctx SpecContext,
		change func(fields []any) []any,
	) {
		layer := MustOpenContext(svclayer.Open(ctx, node))
		cfg := timedReadConfig(chs, false)
		delete(cfg, "device")
		endpoints, ok := cfg["endpoints"].([]any)
		Expect(ok).To(BeTrue())
		wind, ok := endpoints[1].(map[string]any)
		Expect(ok).To(BeTrue())
		fields, ok := wind["fields"].([]any)
		Expect(ok).To(BeTrue())
		wind["fields"] = change(fields)
		var env imex.Envelope
		Expect(json.Unmarshal(MustSucceed(json.Marshal(lo.Assign(
			map[string]any{"version": 4, "type": "http_read", "name": "Weather"},
			cfg,
		))), &env)).To(Succeed())
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := importFile(ctx, tx, layer, env)
			return err
		})).To(Succeed())
		tasks := retrieveTasks(ctx, node, layer, "http_read")
		Expect(tasks).To(HaveLen(1))
		var stored http.ReadConfig
		Expect(MustSucceed(layer.HTTP.Read.Read(ctx, node.DB, tasks["Weather"].Key)).
			Unmarshal(&stored)).To(Succeed())
		Expect(lo.Map(stored.Endpoints, func(
			ep http.ReadEndpoint,
			_ int,
		) []channel.Key {
			return lo.FlatMap(ep.Messages, func(
				m icd.ReadMessage,
				_ int,
			) []channel.Key {
				return lo.Map(m.Bindings, func(b icd.ReadBinding, _ int) channel.Key {
					return b.Channel
				})
			})
		})).To(Equal([][]channel.Key{{chs[1].Key()}, {0}}))
	},
		Entry("that is its only field", func(fields []any) []any { return fields[:1] }),
		Entry("whose only field is disabled", func(fields []any) []any {
			for _, f := range fields[1:] {
				field, ok := f.(map[string]any)
				Expect(ok).To(BeTrue())
				field["disabled"] = true
			}
			return fields
		}),
	)

	DescribeTable("Should import one OPC UA task with the time of its first node", func(
		ctx SpecContext,
		starts int,
	) {
		for range starts - 1 {
			Expect(MustSucceed(svclayer.Open(ctx, node)).Close(ctx)).To(Succeed())
		}
		layer := MustOpenContext(svclayer.Open(ctx, node))
		env := pressFile()
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := importFile(ctx, tx, layer, env)
			return err
		})).To(Succeed())
		tasks := retrieveTasks(ctx, node, layer, "opc_read")
		Expect(tasks).To(HaveLen(1))
		var cfg opcua.ReadConfig
		Expect(MustSucceed(layer.OPCUA.Read.Read(ctx, node.DB, tasks["Press"].Key)).
			Unmarshal(&cfg)).To(Succeed())
		Expect(cfg.Time).To(HaveValue(HaveField("NodeID", "ns=2;s=T1")))
		Expect(lo.FilterMap(cfg.Channels, func(
			ch opcua.ReadChannel,
			_ int,
		) (channel.Key, bool) {
			return ch.Channel, !ch.Disabled
		})).To(Equal([]channel.Key{chs[1].Key()}))
		warnings := retrieveWarnings(
			ctx, node, layer, "Imported a task with some channels disabled",
		)
		Expect(warnings).To(HaveLen(1))
		Expect(warnings[0].Name).To(Equal("Press"))
		Expect(warnings[0].Description).
			To(ContainSubstring(`are disabled: "ns=2;s=T2", "ns=2;s=v2".`))
	},
		Entry("after the upgrade", 1),
		Entry("after a second start, with no sample in any channel", 2),
	)
})
