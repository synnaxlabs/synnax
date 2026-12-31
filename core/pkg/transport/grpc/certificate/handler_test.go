// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package certificate_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/api/certificate"
	svccertificate "github.com/synnaxlabs/synnax/pkg/service/certificate"
	certificatepb "github.com/synnaxlabs/synnax/pkg/service/certificate/pb"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	grpccertificate "github.com/synnaxlabs/synnax/pkg/transport/grpc/certificate"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var details = svccertificate.Details{
	Subject:   "CN=plant",
	Issuer:    "CN=plant",
	NotBefore: telem.TimeStamp(1),
	NotAfter:  telem.TimeStamp(2),
	Sha1:      "aa",
	Sha256:    "bb",
}

var _ = Describe("Create", func() {
	It("Should decode a file certificate input and the flag", func(ctx SpecContext) {
		var received certificate.CreateRequest
		transport.CertificateCreate.BindHandler(func(
			_ context.Context,
			req certificate.CreateRequest,
		) (certificate.CreateResponse, error) {
			received = req
			return certificate.CreateResponse{}, nil
		})
		client := grpccertificate.NewCertificateCreateServiceClient(conn)
		keyFile := "key.pem"
		MustSucceed(client.Exec(ctx, &grpccertificate.CreateRequest{
			Certificates: []*grpccertificate.Input{{
				Name:           "Plant",
				Source:         string(secret.SourceFile),
				Path:           "/etc/plant/cert.pem",
				PrivateKeyFile: &keyFile,
				Details:        MustSucceed(certificatepb.DetailsToPB(details)),
				Rack:           3,
			}},
			RenameIfTaken: true,
		}))
		Expect(received.RenameIfTaken).To(BeTrue())
		Expect(received.Certificates).To(Equal([]certificate.Input{{
			Name:           "Plant",
			Source:         secret.SourceFile,
			Path:           "/etc/plant/cert.pem",
			PrivateKeyFile: &keyFile,
			Details:        &details,
			Rack:           rack.Key(3),
		}}))
	})
})

var _ = Describe("Refresh", func() {
	It("Should decode the key and the details", func(ctx SpecContext) {
		var received certificate.RefreshRequest
		transport.CertificateRefresh.BindHandler(func(
			_ context.Context,
			req certificate.RefreshRequest,
		) (struct{}, error) {
			received = req
			return struct{}{}, nil
		})
		client := grpccertificate.NewCertificateRefreshServiceClient(conn)
		key := uuid.New()
		MustSucceed(client.Exec(ctx, &grpccertificate.RefreshRequest{
			Key:     key.String(),
			Details: MustSucceed(certificatepb.DetailsToPB(details)),
		}))
		Expect(
			received,
		).To(Equal(certificate.RefreshRequest{Key: key, Details: details}))
	})
})

var _ = Describe("Delete", func() {
	It("Should decode the keys", func(ctx SpecContext) {
		var received certificate.DeleteRequest
		transport.CertificateDelete.BindHandler(func(
			_ context.Context,
			req certificate.DeleteRequest,
		) (struct{}, error) {
			received = req
			return struct{}{}, nil
		})
		client := grpccertificate.NewCertificateDeleteServiceClient(conn)
		keys := []uuid.UUID{uuid.New(), uuid.New()}
		MustSucceed(client.Exec(ctx, &grpccertificate.DeleteRequest{
			Keys: []string{keys[0].String(), keys[1].String()},
		}))
		Expect(received).To(Equal(certificate.DeleteRequest{Keys: keys}))
	})
	It("Should reject a key that is not a UUID", func(ctx SpecContext) {
		transport.CertificateDelete.BindHandler(func(
			context.Context,
			certificate.DeleteRequest,
		) (struct{}, error) {
			return struct{}{}, nil
		})
		client := grpccertificate.NewCertificateDeleteServiceClient(conn)
		Expect(client.Exec(ctx, &grpccertificate.DeleteRequest{
			Keys: []string{"not-a-uuid"},
		})).Error().To(MatchError(ContainSubstring(`"path":["keys"]`)))
	})
})

var _ = Describe("Dispatch", func() {
	It("Should decode the key and the JSON actions", func(ctx SpecContext) {
		var received certificate.DispatchRequest
		transport.CertificateDispatch.BindHandler(func(
			_ context.Context,
			req certificate.DispatchRequest,
		) (certificate.DispatchResponse, error) {
			received = req
			return certificate.DispatchResponse{}, nil
		})
		client := grpccertificate.NewCertificateDispatchServiceClient(conn)
		key := uuid.New()
		MustSucceed(client.Exec(ctx, &grpccertificate.DispatchRequest{
			Key:         key.String(),
			DispatchKey: "dk",
			Actions: [][]byte{
				[]byte(`{"type":"set","set":{"path":["name"],"value":"Plant"}}`),
			},
		}))
		Expect(received).To(Equal(certificate.DispatchRequest{
			Key:         key,
			DispatchKey: "dk",
			Actions: []svccertificate.Action{svccertificate.NewSetAction(
				svccertificate.SetPayload{Path: []string{"name"}, Value: "Plant"},
			)},
		}))
	})
	It("Should reject an action that is not JSON", func(ctx SpecContext) {
		transport.CertificateDispatch.BindHandler(func(
			context.Context,
			certificate.DispatchRequest,
		) (certificate.DispatchResponse, error) {
			return certificate.DispatchResponse{}, nil
		})
		client := grpccertificate.NewCertificateDispatchServiceClient(conn)
		Expect(client.Exec(ctx, &grpccertificate.DispatchRequest{
			Key:     uuid.New().String(),
			Actions: [][]byte{[]byte("{")},
		})).Error().To(MatchError(
			ContainSubstring("failed to decode certificate.Action"),
		))
	})
})

var _ = Describe("Invalid keys", func() {
	It("Should reject a created certificate with a bad key", func(ctx SpecContext) {
		transport.CertificateCreate.BindHandler(func(
			context.Context,
			certificate.CreateRequest,
		) (certificate.CreateResponse, error) {
			return certificate.CreateResponse{}, nil
		})
		Expect(grpccertificate.NewCertificateCreateServiceClient(conn).Exec(
			ctx,
			&grpccertificate.CreateRequest{
				Certificates: []*grpccertificate.Input{{Key: "bad"}},
			},
		),
		).Error().To(MatchError(ContainSubstring(`"path":["certificates"`)))
	})

	It("Should reject a refresh with a bad key", func(ctx SpecContext) {
		transport.CertificateRefresh.BindHandler(func(
			context.Context,
			certificate.RefreshRequest,
		) (struct{}, error) {
			return struct{}{}, nil
		})
		Expect(grpccertificate.NewCertificateRefreshServiceClient(conn).Exec(
			ctx,
			&grpccertificate.RefreshRequest{Key: "bad"},
		)).Error().To(MatchError(ContainSubstring(`"path":["key"`)))
	})

	It("Should reject a dispatch with a bad key", func(ctx SpecContext) {
		transport.CertificateDispatch.BindHandler(func(
			context.Context,
			certificate.DispatchRequest,
		) (certificate.DispatchResponse, error) {
			return certificate.DispatchResponse{}, nil
		})
		Expect(grpccertificate.NewCertificateDispatchServiceClient(conn).Exec(
			ctx,
			&grpccertificate.DispatchRequest{Key: "bad"},
		)).Error().To(MatchError(ContainSubstring(`"path":["key"`)))
	})
})
