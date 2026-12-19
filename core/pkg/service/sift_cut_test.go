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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secretversions "github.com/synnaxlabs/synnax/pkg/service/secret/versions"
	"github.com/synnaxlabs/synnax/pkg/service/sift"
	"github.com/synnaxlabs/synnax/pkg/service/sift/environment"
	siftv0 "github.com/synnaxlabs/synnax/pkg/service/sift/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	taskv4 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v4"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/types"
)

var _ = Describe("Sift cut", func() {
	var (
		node     testutil.Node
		coreRack rack.Rack
	)
	BeforeEach(func(ctx SpecContext) {
		node, coreRack = newCoreRackNode(ctx, environment.Integration, device.Device{
			Key:        "plant-sift",
			Location:   "Sift",
			Make:       "sift",
			Model:      "Sift",
			Name:       "Production",
			Properties: map[string]any{"uri": "ftp://api.siftstack.com/path"},
		})
	})

	// storeStaging stores a legacy Sift device with an API key, which moves on open.
	storeStaging := func(ctx SpecContext) {
		GinkgoHelper()
		markChainApplied(
			ctx,
			node.DB,
			types.Name[secret.Secret](),
			secretversions.NewMigrations(coreRack.Key),
		)
		apiKey := secret.Secret{Variant: secret.StoredSecret{
			Base: secret.Base{Key: uuid.New(), Name: "Sift API key"},
		}}
		Expect(gorp.WrapWriter[secret.Key, *secret.Secret](node.DB).Set(ctx, &apiKey)).
			To(Succeed())
		Expect(gorp.WrapWriter[device.Key, *device.Device](node.DB).Set(
			ctx,
			&device.Device{
				Key:      "staging-sift",
				Rack:     coreRack.Key,
				Location: "Sift",
				Make:     "sift",
				Model:    "Sift",
				Name:     "Staging",
				Properties: map[string]any{
					"uri":     "https://api.siftstack.com",
					"api_key": apiKey.Base().Key.String(),
				},
			},
		)).To(Succeed())
	}

	Describe("A stream config that a 0.62 Core stored", func() {
		// storeStream stores a sift_stream task and its v0 config on dev, as a 0.62
		// Core stored them, and returns the key of the task.
		storeStream := func(ctx SpecContext, dev device.Key) uuid.UUID {
			GinkgoHelper()
			markTaskChain(ctx, node.DB, "v62_task_drop_snapshot")
			markApplied(
				ctx,
				node.DB,
				types.Name[sift.StreamConfig](),
				"v61_dangling_references",
			)
			cfg := siftv0.StreamConfig{Key: uuid.New(), Device: dev, Asset: "rig"}
			key := cfg.Key
			Expect(
				gorp.WrapWriter[uuid.UUID, *siftv0.StreamConfig](
					node.DB,
				).Set(ctx, &cfg),
			).
				To(Succeed())
			Expect(gorp.WrapWriter[taskv4.Key, *taskv4.Task](node.DB).Set(
				ctx,
				&taskv4.Task{
					Key:  key,
					Name: "Stream",
					Type: sift.StreamTaskType,
					Rack: coreRack.Key,
				},
			)).To(Succeed())
			return key
		}

		// opened opens the layer on the store, then returns the stored config and the
		// task of key.
		opened := func(ctx SpecContext, key uuid.UUID) (sift.StreamConfig, task.Task) {
			GinkgoHelper()
			layer := MustOpenContext(svclayer.Open(ctx, node))
			var cfg sift.StreamConfig
			Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *sift.StreamConfig]().
				Where(gorp.MatchKeys[uuid.UUID, *sift.StreamConfig](key)), &cfg).
				Exec(ctx, node.DB)).To(Succeed())
			var t task.Task
			Expect(layer.Task.NewRetrieve().
				Where(task.MatchKeys(key)).
				Entry(&t).
				Exec(ctx, node.DB)).To(Succeed())
			return cfg, t
		}

		It("Should point the config at the environment of its moved device", func(
			ctx SpecContext,
		) {
			storeStaging(ctx)
			key := storeStream(ctx, "staging-sift")
			cfg, t := opened(ctx, key)
			env := device.TypedKey("staging-sift")
			Expect(cfg.Device).To(HaveValue(Equal(env)))
			Expect(cfg.Asset).To(Equal("rig"))
			Expect(t.Config).To(HaveKeyWithValue("device", env.String()))
		})

		It("Should clear the device of a config whose device was dropped",
			func(ctx SpecContext) {
				key := storeStream(ctx, "plant-sift")
				cfg, t := opened(ctx, key)
				Expect(cfg.Device).To(BeNil())
				Expect(cfg.Asset).To(Equal("rig"))
				Expect(t.Config).ToNot(HaveKey("device"))
			},
		)
	})

	It("Should keep a legacy Sift device with no API key on open", func(
		ctx SpecContext,
	) {
		Expect(gorp.WrapWriter[device.Key, *device.Device](node.DB).Set(
			ctx,
			&device.Device{
				Key:        "keyless-sift",
				Rack:       coreRack.Key,
				Location:   "Sift",
				Make:       "sift",
				Model:      "Sift",
				Name:       "Keyless",
				Properties: map[string]any{"uri": "https://api.siftstack.com"},
			},
		)).To(Succeed())
		layer := MustOpenContext(svclayer.Open(ctx, node))
		var e environment.Environment
		Expect(layer.Sift.Environments.NewRetrieve().
			Where(environment.MatchKeys(device.TypedKey("keyless-sift"))).
			Entry(&e).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(e.APIKey).To(BeNil())
		var st environment.Status
		Expect(layer.Status.NewRetrieve[environment.StatusDetails]().
			Where(status.MatchOwners[environment.StatusDetails](e.ResourceID())).
			Entry(&st).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(st.Variant).To(Equal(status.VariantError))
		Expect(st.Message).To(Equal("API key not set"))
	})

	It("Should drop a legacy Sift device whose URI does not parse on open", func(
		ctx SpecContext,
	) {
		layer := MustOpenContext(svclayer.Open(ctx, node))

		Expect(layer.Sift.Environments.NewRetrieve().
			Where(environment.MatchKeys(device.TypedKey("plant-sift"))).
			Exists(ctx, node.DB)).To(BeFalse())
		Expect(layer.Device.NewRetrieve().
			Where(gorp.MatchKeys[device.Key, *device.Device]("plant-sift")).
			Exists(ctx, node.DB)).To(BeFalse())
		Expect(node.DB.Get([]byte("sy_device_quarantine/plant-sift"))).
			Error().To(MatchError(query.ErrNotFound))
	})

	It("Should point the policies on a legacy Sift device at its environment", func(
		ctx SpecContext,
	) {
		storeStaging(ctx)
		one := storeRetrievePolicy(
			ctx,
			node.DB,
			device.Device{Key: "staging-sift"}.ResourceID(),
		)
		every := storeRetrievePolicy(
			ctx,
			node.DB,
			resource.ID{Type: resource.TypeDevice},
		)
		layer := MustOpenContext(svclayer.Open(ctx, node))
		Expect(policyObjects(ctx, layer, node.DB, one)).To(Equal([]resource.ID{
			environment.ResourceID(device.TypedKey("staging-sift")),
		}))
		Expect(policyObjects(ctx, layer, node.DB, every)).To(ContainElements(
			resource.ID{Type: resource.TypeDevice},
			resource.ID{Type: resource.TypeSiftEnvironment},
		))
	})

	It("Should remove the policy objects of a dropped Sift device", func(
		ctx SpecContext,
	) {
		one := storeRetrievePolicy(
			ctx,
			node.DB,
			device.Device{Key: "plant-sift"}.ResourceID(),
		)
		every := storeRetrievePolicy(
			ctx,
			node.DB,
			resource.ID{Type: resource.TypeDevice},
		)
		layer := MustOpenContext(svclayer.Open(ctx, node))
		Expect(policyObjects(ctx, layer, node.DB, one)).To(BeEmpty())
		Expect(policyObjects(ctx, layer, node.DB, every)).To(ContainElements(
			resource.ID{Type: resource.TypeDevice},
			resource.ID{Type: resource.TypeSiftEnvironment},
		))
	})
})
