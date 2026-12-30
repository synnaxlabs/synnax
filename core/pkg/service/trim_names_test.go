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
	"os"
	"path/filepath"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/can/bus"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	certtestutil "github.com/synnaxlabs/synnax/pkg/service/certificate/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/ni/chassis"
	nidevice "github.com/synnaxlabs/synnax/pkg/service/ni/device"
	"github.com/synnaxlabs/synnax/pkg/service/pagerduty"
	pagerdutyv1 "github.com/synnaxlabs/synnax/pkg/service/pagerduty/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	statusversions "github.com/synnaxlabs/synnax/pkg/service/status/versions"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	taskv2 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v2"
	taskv4 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v4"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	xcolor "github.com/synnaxlabs/x/color"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/types"
)

// weatherReadConfig returns an HTTP read config with one field and no channel.
func weatherReadConfig() map[string]any {
	return map[string]any{
		"device": "weather-api",
		"rate":   2,
		"endpoints": []any{map[string]any{
			"key": "wind", "method": "GET", "path": "/wind",
			"fields": []any{map[string]any{
				"key": "speed", "pointer": "/speed", "data_type": "float32",
			}},
		}},
	}
}

// storeTasksV4 stores an HTTP read and a PagerDuty alert, both named name, as Core
// v0.62 leaves them.
func storeTasksV4(ctx SpecContext, db *gorp.DB, read, alert task.Key, name string) {
	GinkgoHelper()
	Expect(gorp.WrapWriter[taskv4.Key, *taskv4.Task](db).Set(
		ctx,
		&taskv4.Task{Key: read, Name: name, Type: "http_read"},
		&taskv4.Task{Key: alert, Name: name, Type: pagerduty.AlertTaskType},
	)).To(Succeed())
	Expect(storeReadConfigV4(ctx, db, read, weatherReadConfig())).To(Succeed())
	Expect(gorp.WrapWriter[uuid.UUID, *pagerdutyv1.TaskConfig](db).Set(
		ctx,
		&pagerdutyv1.TaskConfig{Key: alert, RoutingKey: "rk"},
	)).To(Succeed())
}

// storeInlineTasks stores an HTTP read and a PagerDuty alert, both named name, with
// their configs in the tasks.
func storeInlineTasks(
	ctx SpecContext,
	db *gorp.DB,
	read, alert task.Key,
	name string,
) {
	GinkgoHelper()
	Expect(gorp.WrapWriter[taskv2.Key, *taskv2.Task](db).Set(
		ctx,
		&taskv2.Task{
			Key: read, Name: name, Type: "http_read", Config: weatherReadConfig(),
		},
		&taskv2.Task{
			Key:    alert,
			Name:   name,
			Type:   pagerduty.AlertTaskType,
			Config: msgpack.EncodedJSON{"routing_key": "rk"},
		},
	)).To(Succeed())
}

// newOPCUAServer returns a legacy OPC UA server with credentials.
func newOPCUAServer() device.Device {
	GinkgoHelper()
	pem, _ := certtestutil.NewPair()
	return device.Device{
		Make:     "opc",
		Model:    "OPC UA",
		Location: "opc.tcp://localhost:4840",
		Properties: msgpack.EncodedJSON{"connection": map[string]any{
			"endpoint":           "opc.tcp://localhost:4840",
			"username":           "operator",
			"password":           "hunter2",
			"security_mode":      "SignAndEncrypt",
			"security_policy":    "Basic256Sha256",
			"server_certificate": pem,
			"client_certificate": "/pki/own/certs/client.der",
			"client_private_key": "/pki/own/private/private.pem",
		}},
	}
}

// newKafkaCluster returns a legacy Kafka cluster with credentials.
func newKafkaCluster() device.Device {
	GinkgoHelper()
	pem, _ := certtestutil.NewPair()
	return device.Device{
		Make:     "kafka",
		Model:    "Kafka",
		Location: "Kafka",
		Properties: msgpack.EncodedJSON{
			"brokers":        []any{"a.local:9092"},
			"secure":         true,
			"ca_certificate": pem,
			"sasl": map[string]any{
				"mechanism": "plain", "username": "user", "password": "hunter2",
			},
		},
	}
}

// newMQTTBroker returns a legacy MQTT broker with credentials.
func newMQTTBroker() device.Device {
	GinkgoHelper()
	pem, key := certtestutil.NewPair()
	path := filepath.Join(GinkgoT().TempDir(), "client.pem")
	Expect(os.WriteFile(path, []byte(pem+key), 0o600)).To(Succeed())
	return device.Device{
		Make:     "mqtt",
		Model:    "MQTT broker",
		Location: "broker.local",
		Properties: msgpack.EncodedJSON{
			"secure":    true,
			"ca_file":   "/pki/ca.pem",
			"cert_file": path,
			"key_file":  path,
			"username":  "user",
			"password":  "hunter2",
		},
	}
}

// newHTTPServer returns a legacy HTTP server with credentials.
func newHTTPServer() device.Device {
	GinkgoHelper()
	return device.Device{
		Make:     "http",
		Model:    "HTTP server",
		Location: "api.example.com:8443",
		Properties: msgpack.EncodedJSON{
			"version": 1,
			"auth":    map[string]any{"type": "bearer", "token": "hunter2"},
		},
	}
}

var _ = Describe("Names with spaces at an end of an older release", func() {
	It("Should number a label whose trimmed name is taken", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		Expect(MustSucceed(layer.Open(ctx, n)).Close(ctx)).To(Succeed())
		c := color.Ref{Variant: color.FixedRef{Value: xcolor.Color{A: 255}}}
		Expect(gorp.WrapWriter[label.Key, *label.Label](n.DB).Set(
			ctx,
			&label.Label{Key: uuid.New(), Name: "Tank", Color: c},
			&label.Label{Key: uuid.New(), Name: "Tank ", Color: c},
		)).To(Succeed())
		forgetApplied(ctx, n.DB, "Label", "v63_trim_names")
		forgetApplied(ctx, n.DB, "Composition", "v63_number_trimmed_names")
		l := MustOpenContext(layer.Open(ctx, n))
		var stored []label.Label
		Expect(l.Label.NewRetrieve().Entries(&stored).Exec(ctx, n.DB)).To(Succeed())
		Expect(stored).To(ConsistOf(
			HaveField("Name", "Tank"),
			HaveField("Name", "Tank (1)"),
		))
	})

	It("Should number a group whose trimmed name is taken", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		Expect(MustSucceed(layer.Open(ctx, n)).Close(ctx)).To(Succeed())
		parent := group.Group{Key: uuid.New(), Name: "Rig", Scope: resource.TypeColor}
		inRig := func(name string) *group.Group {
			return &group.Group{
				Key:    uuid.New(),
				Name:   name,
				Scope:  resource.TypeColor,
				Parent: new(parent.ResourceID()),
			}
		}
		Expect(gorp.WrapWriter[group.Key, *group.Group](n.DB).Set(
			ctx, &parent, inRig("Tank"), inRig(" Tank"),
		)).To(Succeed())
		forgetApplied(ctx, n.DB, "Group", "v63_trim_names")
		forgetApplied(ctx, n.DB, "Composition", "v63_number_trimmed_names")
		// A build of main numbered names under this key before it trimmed any.
		markApplied(ctx, n.DB, "Composition", "v63_number_duplicate_names")
		l := MustOpenContext(layer.Open(ctx, n))
		var stored []group.Group
		Expect(l.Group.NewRetrieve().
			Where(group.MatchParents(parent.ResourceID())).
			Entries(&stored).
			Exec(ctx, n.DB)).To(Succeed())
		Expect(stored).To(ConsistOf(
			HaveField("Name", "Tank"),
			HaveField("Name", "Tank (1)"),
		))
	})

	DescribeTable("Should give the corrected name of a record to its status",
		func(
			ctx SpecContext,
			namespace string,
			store func(ctx SpecContext, db *gorp.DB, name string) resource.ID,
		) {
			n := testutil.NewNode(ctx)
			Expect(MustSucceed(layer.Open(ctx, n)).Close(ctx)).To(Succeed())
			owner := store(ctx, n.DB, "Stand 3 ")
			Expect(gorp.WrapWriter[status.Key, *status.Status[any]](n.DB).Set(
				ctx,
				&status.Status[any]{
					Key:     "stored",
					Owner:   &owner,
					Name:    "Stand 3 ",
					Variant: status.VariantSuccess,
					Message: "Connected",
					Time:    telem.Now(),
				},
			)).To(Succeed())
			forgetApplied(ctx, n.DB, namespace, "v63_trim_names")
			l := MustOpenContext(layer.Open(ctx, n))
			var got status.Status[any]
			Expect(l.Status.NewRetrieve[any]().
				Where(status.MatchOwners[any](owner)).
				Entry(&got).
				Exec(ctx, n.DB)).To(Succeed())
			Expect(got.Name).To(Equal("Stand 3"))
		},
		Entry("a rack", "Rack", func(
			ctx SpecContext, db *gorp.DB, name string,
		) resource.ID {
			r := rack.Rack{Key: 0x0001_0100, Name: name}
			Expect(gorp.WrapWriter[rack.Key, *rack.Rack](db).Set(ctx, &r)).To(Succeed())
			return r.ResourceID()
		}),
		Entry("a task", "Task", func(
			ctx SpecContext, db *gorp.DB, name string,
		) resource.ID {
			t := task.Task{Key: uuid.New(), Name: name, Type: pagerduty.AlertTaskType}
			Expect(gorp.WrapWriter[task.Key, *task.Task](db).Set(ctx, &t)).To(Succeed())
			Expect(gorp.WrapWriter[uuid.UUID, *pagerduty.TaskConfig](db).
				Set(ctx, &pagerduty.TaskConfig{Key: t.Key})).To(Succeed())
			return t.ResourceID()
		}),
		Entry("an NI chassis", "ni_chassis", func(
			ctx SpecContext, db *gorp.DB, name string,
		) resource.ID {
			c := chassis.Chassis{
				Key:          uuid.New(),
				Rack:         1,
				Name:         name,
				ResourceName: "{A}",
				Model:        "cDAQ",
			}
			Expect(gorp.WrapWriter[chassis.Key, *chassis.Chassis](db).Set(ctx, &c)).
				To(Succeed())
			return c.ResourceID()
		}),
		Entry("an NI device", "ni_device", func(
			ctx SpecContext, db *gorp.DB, name string,
		) resource.ID {
			d := nidevice.Device{
				Key:          uuid.New(),
				Rack:         1,
				Name:         name,
				ResourceName: "{B}",
				Model:        "9205",
			}
			Expect(gorp.WrapWriter[nidevice.Key, *nidevice.Device](db).Set(ctx, &d)).
				To(Succeed())
			return d.ResourceID()
		}),
	)

	It("Should number an Arc whose trimmed name is taken in its folder", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		Expect(MustSucceed(layer.Open(ctx, n)).Close(ctx)).To(Succeed())
		keys := storeArcs(ctx, n, []string{"", ""}, nil)
		var stored []arc.Arc
		Expect(gorp.BindValues(gorp.NewRetrieve[arc.Key, *arc.Arc]().
			Where(gorp.MatchKeys[arc.Key, *arc.Arc](keys...)), &stored).
			Exec(ctx, n.DB)).To(Succeed())
		for i, name := range []string{"Pump", "Pump "} {
			b := stored[i].Base()
			b.Name = name
			stored[i].SetBase(b)
			Expect(gorp.WrapWriter[arc.Key, *arc.Arc](n.DB).Set(ctx, &stored[i])).
				To(Succeed())
		}
		forgetApplied(ctx, n.DB, "Arc", "v63_trim_names")
		forgetApplied(ctx, n.DB, "Composition", "v63_number_trimmed_names")
		l := MustOpenContext(layer.Open(ctx, n))
		var upgraded []arc.Arc
		Expect(l.Arc.NewRetrieve().Entries(&upgraded).Exec(ctx, n.DB)).To(Succeed())
		names := lo.Map(
			upgraded,
			func(a arc.Arc, _ int) string { return a.Base().Name },
		)
		Expect(names).To(ConsistOf("Pump", "Pump (1)"))
	})

	DescribeTable(
		"Should copy the corrected name of a device to its typed device and its status",
		func(
			ctx SpecContext, name, expected string,
		) {
			key := uuid.MustParse("1a2b3c4d-0000-4000-8000-000000000000")
			n, _ := newLegacyDeviceNode(ctx, device.Device{
				Key:      key.String(),
				Name:     name,
				Make:     "can",
				Model:    "can",
				Location: "can1",
				Properties: msgpack.EncodedJSON{
					"backend": "socketcan", "port": "can1", "bitrate": 250000,
				},
			})
			markChainApplied(
				ctx, n.DB, types.Name[status.Status[any]](), statusversions.Migrations,
			)
			Expect(gorp.WrapWriter[status.Key, *status.Status[any]](n.DB).Set(
				ctx,
				&status.Status[any]{
					Key:     "legacy",
					Owner:   new(device.Device{Key: key.String()}.ResourceID()),
					Name:    name,
					Variant: status.VariantSuccess,
					Message: "Bus connected",
					Details: msgpack.EncodedJSON{"connected": true},
					Time:    telem.Now(),
				},
			)).To(Succeed())
			forgetApplied(ctx, n.DB, "Device", "v63_trim_names")
			l := MustOpenContext(layer.Open(ctx, n))
			var b bus.Bus
			Expect(l.CAN.Buses.NewRetrieve().
				Where(bus.MatchKeys(key)).
				Entry(&b).
				Exec(ctx, n.DB)).To(Succeed())
			Expect(b.Name).To(Equal(expected))
			var carried status.Status[any]
			Expect(l.Status.NewRetrieve[any]().
				Where(status.MatchOwners[any](b.ResourceID())).
				Entry(&carried).
				Exec(ctx, n.DB)).To(Succeed())
			Expect(carried.Name).To(Equal(expected))
			Expect(carried.Message).To(Equal("Bus connected"))
			var all []status.Status[any]
			Expect(l.Status.NewRetrieve[any]().Entries(&all).Exec(ctx, n.DB)).
				To(Succeed())
			Expect(all).ToNot(ContainElement(HaveField("Name", name)))
		},
		Entry("with only spaces", "  ", "Device 1a2b3c4d"),
		Entry("with a space at the end", "Engine bus ", "Engine bus"),
	)

	DescribeTable(
		"Should name the credentials of a device after its corrected name",
		func(
			ctx SpecContext,
			newDevice func() device.Device,
			name, corrected string,
			secretNames, certificateNames []string,
		) {
			dev := newDevice()
			dev.Key, dev.Name = "1a2b3c4d-0000-4000-8000-000000000000", name
			n, _ := newCoreRackNode(ctx, rack.Integration(dev.Make), dev)
			forgetApplied(ctx, n.DB, "Device", "v63_trim_names")
			l := MustOpenContext(layer.Open(ctx, n))

			named := func(suffixes []string) []string {
				return lo.Map(suffixes, func(suffix string, _ int) string {
					return corrected + " " + suffix
				})
			}
			var secrets []secret.Secret
			Expect(l.Secret.NewRetrieve().Entries(&secrets).Exec(ctx, n.DB)).
				To(Succeed())
			Expect(lo.Map(secrets, func(s secret.Secret, _ int) string {
				return s.Base().Name
			})).To(ConsistOf(named(secretNames)))
			var certs []certificate.Certificate
			Expect(l.Certificate.NewRetrieve().Entries(&certs).Exec(ctx, n.DB)).
				To(Succeed())
			Expect(lo.Map(certs, func(c certificate.Certificate, _ int) string {
				return c.Base().Name
			})).To(ConsistOf(named(certificateNames)))
			for _, c := range certs {
				var statuses []status.Status[any]
				Expect(l.Status.NewRetrieve[any]().
					Where(status.MatchOwners[any](c.ResourceID())).
					Entries(&statuses).
					Exec(ctx, n.DB)).To(Succeed())
				for _, s := range statuses {
					Expect(s.Name).To(Equal(c.Base().Name))
				}
			}
		},
		Entry(
			"an OPC UA server with a name of only spaces",
			newOPCUAServer,
			"  ",
			"Device 1a2b3c4d",
			[]string{"password"},
			[]string{"server certificate", "client certificate"},
		),
		Entry(
			"an OPC UA server with a name that has spaces at its ends",
			newOPCUAServer,
			" Plant\u00A0",
			"Plant",
			[]string{"password"},
			[]string{"server certificate", "client certificate"},
		),
		Entry(
			"a Kafka cluster with a name of only spaces",
			newKafkaCluster,
			"  ",
			"Device 1a2b3c4d",
			[]string{"password"},
			[]string{"CA"},
		),
		Entry(
			"a Kafka cluster with a name that has spaces at its ends",
			newKafkaCluster,
			" Plant\u00A0",
			"Plant",
			[]string{"password"},
			[]string{"CA"},
		),
		Entry(
			"an MQTT broker with a name of only spaces",
			newMQTTBroker,
			"  ",
			"Device 1a2b3c4d",
			[]string{"password", "client private key"},
			[]string{"CA", "client"},
		),
		Entry(
			"an MQTT broker with a name that has spaces at its ends",
			newMQTTBroker,
			" Plant\u00A0",
			"Plant",
			[]string{"password", "client private key"},
			[]string{"CA", "client"},
		),
		Entry(
			"an HTTP server with a name of only spaces",
			newHTTPServer,
			"  ",
			"Device 1a2b3c4d",
			[]string{"token"},
			nil,
		),
		Entry(
			"an HTTP server with a name that has spaces at its ends",
			newHTTPServer,
			" Plant\u00A0",
			"Plant",
			[]string{"token"},
			nil,
		),
	)

	DescribeTable("Should name an ICD and a secret after the corrected name of a task",
		func(
			ctx SpecContext,
			lastApplied string,
			storeTasks func(ctx SpecContext, db *gorp.DB, read, alert task.Key, name string),
			name, expectedICD, expectedSecret string,
		) {
			n, _ := newLegacyDeviceNode(ctx, device.Device{
				Key:        "weather-api",
				Location:   "api.example.com:8443",
				Make:       "http",
				Model:      "HTTP server",
				Name:       "Weather API",
				Properties: msgpack.EncodedJSON{"version": 1, "secure": false},
			})
			var (
				read  = uuid.MustParse("1a2b3c4d-0000-4000-8000-000000000000")
				alert = uuid.MustParse("5e6f7a8b-0000-4000-8000-000000000000")
			)
			markTaskChain(ctx, n.DB, lastApplied)
			storeTasks(ctx, n.DB, read, alert, name)

			l := MustOpenContext(layer.Open(ctx, n))
			var icds []icd.ICD
			Expect(l.ICD.NewRetrieve().Entries(&icds).Exec(ctx, n.DB)).To(Succeed())
			Expect(icds).To(ConsistOf(HaveField("Name", expectedICD)))
			var secrets []secret.Secret
			Expect(l.Secret.NewRetrieve().Entries(&secrets).Exec(ctx, n.DB)).
				To(Succeed())
			Expect(lo.Map(secrets, func(s secret.Secret, _ int) string {
				return s.Base().Name
			})).To(ConsistOf(expectedSecret))
			var tasks []task.Task
			Expect(l.Task.NewRetrieve().
				Where(task.MatchKeys(read, alert)).
				Entries(&tasks).
				Exec(ctx, n.DB)).To(Succeed())
			Expect(tasks).To(HaveLen(2))
			for _, t := range tasks {
				Expect(t.Name).To(Equal(strings.TrimSpace(t.Name)))
				Expect(t.Name).ToNot(BeEmpty())
			}
		},
		Entry("from Core v0.62, with spaces at the ends",
			"v62_task_drop_snapshot", storeTasksV4, " Weather ",
			"Weather", "Weather routing key"),
		Entry("from Core v0.62, with only spaces",
			"v62_task_drop_snapshot", storeTasksV4, "  ",
			"Task 1a2b3c4d", "Task 5e6f7a8b routing key"),
		Entry("from a Core that kept configs in the task, with spaces at the ends",
			"v56_task_uuid_key", storeInlineTasks, " Weather ",
			"Weather", "Weather routing key"),
		Entry("from a Core that kept configs in the task, with only spaces",
			"v56_task_uuid_key", storeInlineTasks, "  ",
			"http_read 1a2b3c4d", "pagerduty_alert 5e6f7a8b routing key"),
		Entry("from a Core that kept configs in the task, with an empty name",
			"v56_task_uuid_key", storeInlineTasks, "",
			"http_read 1a2b3c4d", "pagerduty_alert 5e6f7a8b routing key"),
	)
})
