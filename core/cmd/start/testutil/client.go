// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil calls the API of a Core that a spec starts.
package testutil

import (
	"bytes"
	"encoding/json/v2"
	"io"
	"net/http"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/api/auth/session"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

// Client is the root user of a Core with no TLS.
type Client struct {
	// Address is the host and the port of the Core.
	Address string
	token   string
}

// LogIn returns a Client of the Core at address, whose root user is synnax with the
// given password.
func LogIn(address, password string) Client {
	GinkgoHelper()
	c := Client{Address: address}
	var res struct {
		Token string `json:"token"`
	}
	Expect(json.Unmarshal(
		c.Post("auth/session/create", session.CreateRequest{
			Proof: auth.Proof{Variant: auth.PasswordProof{
				Credentials: auth.Credentials{Username: "synnax", Password: password},
			}},
		}),
		&res,
	)).To(Succeed())
	c.token = res.Token
	return c
}

// Post sends body to the endpoint at path and returns the answer.
func (c Client) Post(path string, body any) []byte {
	GinkgoHelper()
	status, data := c.Try(path, body)
	Expect(status).To(Equal(http.StatusOK), string(data))
	return data
}

// Try sends body to the endpoint at path, and returns the status and the answer.
func (c Client) Try(path string, body any) (int, []byte) {
	GinkgoHelper()
	req := MustSucceed(http.NewRequest(
		http.MethodPost,
		"http://"+c.Address+"/api/v1/"+path,
		bytes.NewReader(MustSucceed(json.Marshal(body))),
	))
	req.Header.Set("Content-Type", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	return MustSucceed2(send(req))
}

func send(req *http.Request) (status int, body []byte, err error) {
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	res, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { err = errors.Combine(err, res.Body.Close()) }()
	body, err = io.ReadAll(res.Body)
	return res.StatusCode, body, err
}
