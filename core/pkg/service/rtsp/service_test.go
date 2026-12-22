// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package rtsp_test

import (
	"encoding/json/v2"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/rtsp"
	"github.com/synnaxlabs/synnax/pkg/service/rtsp/camera"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Service", func() {
	It("Should require its services", func(ctx SpecContext) {
		Expect(rtsp.OpenService(ctx)).Error().To(MatchError(validate.ErrValidation))
	})

	It("Should store the config of each task type", func() {
		stores := svc.RTSP.Stores()
		types := make([]string, 0, len(stores))
		for _, s := range stores {
			types = append(types, s.Type())
		}
		Expect(types).To(ConsistOf(scanTaskType, readTaskType))
	})

	Describe("Read config hash", func() {
		// hashes returns the hash of a read config of livePath before and after edit
		// changes its camera, as its stored task has it.
		hashes := func(
			ctx SpecContext,
			path string,
			value func(c camera.Camera) any,
		) (before, after string) {
			GinkgoHelper()
			c := createCamera(ctx, createRack(ctx), 554, withRead(
				livePath, createVirtual(ctx, telem.VideoT),
			))
			cfg := rtsp.ReadConfig{Device: &c.Key, Path: livePath}
			var config msgpack.EncodedJSON
			Expect(json.Unmarshal(MustSucceed(json.Marshal(cfg)), &config)).
				To(Succeed())
			t := task.Task{
				Name:   "Flame Trench Video",
				Type:   readTaskType,
				Rack:   c.Rack,
				Config: config,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Task.NewWriter(tx).Create(ctx, &t)
			})).To(Succeed())
			stored := func() string {
				GinkgoHelper()
				var found task.Task
				Expect(svc.Task.NewRetrieve().
					Where(task.MatchKeys(t.Key)).
					Entry(&found).
					Exec(ctx, db)).To(Succeed())
				Expect(found.ConfigHash).ToNot(BeEmpty())
				return found.ConfigHash
			}
			before = stored()
			editCamera(ctx, c.Key, path, value(c))
			return before, stored()
		}

		It("Should change with the address of the camera", func(ctx SpecContext) {
			before, after := hashes(ctx, "address", func(camera.Camera) any {
				return map[string]any{"host": "10.0.0.6"}
			})
			Expect(after).ToNot(Equal(before))
		})

		It("Should change with the channel of its stream", func(ctx SpecContext) {
			before, after := hashes(ctx, "reads", func(camera.Camera) any {
				return []camera.Read{{
					Path: livePath, Channel: createVirtual(ctx, telem.VideoT).Key(),
				}}
			})
			Expect(after).ToNot(Equal(before))
		})

		It("Should change with the login of the camera", func(ctx SpecContext) {
			before, after := hashes(ctx, "auth", func(camera.Camera) any {
				return camera.Auth{Variant: camera.UsernameAuth{Username: "viewer"}}
			})
			Expect(after).ToNot(Equal(before))
		})

		It("Should keep with the name of the camera", func(ctx SpecContext) {
			before, after := hashes(ctx, "name", func(camera.Camera) any {
				return "Pad Camera"
			})
			Expect(after).To(Equal(before))
		})

		It("Should keep with the channel of another stream", func(ctx SpecContext) {
			before, after := hashes(ctx, "reads", func(c camera.Camera) any {
				return append(c.Reads, camera.Read{
					Path: "/other", Channel: createVirtual(ctx, telem.VideoT).Key(),
				})
			})
			Expect(after).To(Equal(before))
		})
	})
})
