// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package api_test

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api"
	apiimpact "github.com/synnaxlabs/synnax/pkg/api/impact"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	panelversions "github.com/synnaxlabs/synnax/pkg/service/panel/versions"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/encoding/zip"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Refusal of the files of a tree", func() {
	var (
		stand project.Project
		valve string
		list  log.Log
	)
	BeforeEach(func(ctx SpecContext) {
		stand = project.Project{Name: "stand-" + uuid.New().String()}
		valve = "Valve " + uuid.New().String()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := svc.Project.NewWriter(tx).Create(ctx, &stand); err != nil {
				return err
			}
			valves := []enumeration.Enumeration{{
				Name:    valve,
				Project: &stand.Key,
				Entries: []enumeration.Entry{{Key: "open", Name: "Open", Value: 1}},
			}}
			err := svc.Enumeration.NewWriter(tx).CreateMany(ctx, valves)
			if err != nil {
				return err
			}
			list = defaults.Fill(log.Log{Name: "Events", Project: &stand.Key})
			return svc.Log.NewWriter(tx).Create(ctx, &list)
		})).To(Succeed())
	})
	// apply applies files as the root user, as the global unit with no base.
	apply := func(files map[string]string) error {
		GinkgoHelper()
		body := zip.Files{"params.json": MustSucceed(json.Codec.Encode(
			apiimpact.UnitApplyParams{UnitPlanParams: apiimpact.UnitPlanParams{
				Commit: strings.Repeat("a", 40),
			}},
		))}
		for name, text := range files {
			body["files/"+name] = []byte(text)
		}
		req := httptest.NewRequest(
			http.MethodPost,
			"/api/v1/impact/unit/apply",
			bytes.NewReader(MustSucceed(zip.Codec.Encode(body))),
		)
		req.Header.Set("Content-Type", zip.Codec.ContentType())
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Authorization", "Bearer "+rootToken)
		res := send(req)
		defer func() { Expect(res.Body.Close()).To(Succeed()) }()
		data := MustSucceed(io.ReadAll(res.Body))
		if res.StatusCode == http.StatusOK {
			return nil
		}
		var pld errors.Payload
		Expect(json.Codec.Decode(data, &pld)).To(Succeed(), string(data))
		return api.NewErrorCodec().Decode(pld)
	}

	It("Should name the file and the project that holds its name", func() {
		Expect(apply(map[string]string{
			"enumerations/valve.json": fmt.Sprintf(
				`{"type":"enumeration","version":1,"name":%q,"entries":[`+
					`{"key":"open","name":"Open","value":1}]}`,
				valve,
			),
		})).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("enumerations/valve.json: name: ")),
			MatchError(ContainSubstring(
				"already exists in the project "+stand.Name,
			)),
		))
	})

	It("Should name the file and the records of a link into a project", func() {
		Expect(apply(map[string]string{
			"panels/operations.json": fmt.Sprintf(`{
				"type": "panel", "version": %d, "name": "Operations",
				"root": {"variant": "leaf", "tabs": [{
					"key": %q, "variant": "resource",
					"resource": {"type": "log", "project": %q, "key": %q}
				}]}
			}`, panelversions.Latest, uuid.New(), stand.Name, list.Name),
		})).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("panels/operations.json: ")),
			MatchError(ContainSubstring(
				"is in Global, so it cannot use log "+list.Name+
					" of project "+stand.Name,
			)),
			Not(MatchError(ContainSubstring(list.Key.String()))),
			Not(MatchError(ContainSubstring(stand.Key.String()))),
		))
	})
})
