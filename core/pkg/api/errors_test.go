// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package api_test

import (
	"context"
	"io"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/freighter"
	fgrpc "github.com/synnaxlabs/freighter/grpc"
	"github.com/synnaxlabs/freighter/recovery"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api"
	"github.com/synnaxlabs/synnax/pkg/api/arc"
	"github.com/synnaxlabs/synnax/pkg/api/idempotency"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/license"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/fault"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
	"google.golang.org/grpc"
	"google.golang.org/grpc/status"
)

var _ = Describe("NewErrorCodec", func() {
	codec := api.NewErrorCodec()
	DescribeTable(
		"Should encode every error an API handler returns as a registered type",
		func(err error, errType string) {
			pld := codec.Encode(err, false)
			Expect(pld.Type).To(Equal(errType))
			Expect(codec.Decode(pld)).To(MatchError(err))
		},
		Entry("EOF", io.EOF, "freighter.eof"),
		Entry("stream closed", freighter.ErrStreamClosed, "freighter.stream_closed"),
		Entry("panic", recovery.ErrPanic, "sy.internal"),
		Entry("not found", query.ErrNotFound, "sy.query.not_found"),
		Entry(
			"unique violation",
			query.ErrUniqueViolation,
			"sy.query.unique_violation",
		),
		Entry(
			"invalid parameters",
			query.ErrInvalidParameters,
			"sy.query.invalid_parameters",
		),
		Entry("unsupported", query.ErrUnsupported, "sy.query.unsupported"),
		Entry("validation", validate.ErrValidation, "sy.validation"),
		Entry("unauthorized", control.ErrUnauthorized, "sy.control.unauthorized"),
		Entry(
			"idempotency key in progress",
			idempotency.ErrInProgress,
			"sy.idempotency.in_progress",
		),
		Entry(
			"idempotency key mismatch",
			idempotency.ErrMismatch,
			"sy.idempotency.mismatch",
		),
		Entry("subject taken", control.ErrSubjectTaken, "sy.control.subject_taken"),
		Entry(
			"invalid credentials",
			auth.ErrInvalidCredentials,
			"sy.auth.invalid-credentials",
		),
		Entry(
			"missing credentials",
			auth.ErrMissingCredentials,
			"sy.auth.missing_credentials",
		),
		Entry(
			"repeated username",
			auth.ErrRepeatedUsername,
			"sy.auth.repeated-username",
		),
		Entry("invalid token", auth.ErrInvalidToken, "sy.auth.invalid_token"),
		Entry("expired token", auth.ErrExpiredToken, "sy.auth.expired_token"),
		Entry("session ended", auth.ErrSessionEnded, "sy.auth.session_ended"),
		Entry("access denied", auth.ErrAccessDenied, "sy.auth.access_denied"),
		Entry("missing license", license.ErrMissing, "sy.license.missing"),
		Entry("expired license", license.ErrExpired, "sy.license.expired"),
		Entry("invalid license", license.ErrInvalid, "sy.license.invalid"),
		Entry("license edition", license.ErrEdition, "sy.license.edition"),
		Entry("license fingerprint", license.ErrFingerprint, "sy.license.fingerprint"),
		Entry("disk full", storage.ErrDiskFull, "sy.storage.full"),
		Entry("too many channels", license.ErrTooMany, "sy.license.too_many"),
	)
	It("Should encode a disk with no space left as a full disk", func() {
		pld := codec.Encode(errors.Wrap(ErrDiskFull, "writing the log"), false)
		Expect(pld.Type).To(Equal("sy.storage.full"))
		Expect(codec.Decode(pld)).To(MatchError(storage.ErrDiskFull))
	})
	DescribeTable(
		"Should keep the wire type of a link refusal",
		func(pld errors.Payload) {
			err := codec.Decode(pld)
			Expect(err).To(MatchError(validate.ErrValidation))
			Expect(codec.Encode(err, false)).To(Equal(pld))
		},
		Entry("provider linked", errors.Payload{
			Type: "sy.validation.provider_linked",
			Data: "user already has an account of the provider linked",
		}),
		Entry("account linked", errors.Payload{
			Type: "sy.validation.account_linked",
			Data: "provider account is linked to another user",
		}),
		Entry("crossed link", errors.Payload{
			Type: "sy.validation.crossed_link",
			Data: "arc Purge is in project A, so it cannot use channel pt_01",
		}),
		Entry("crossed link of a global record", errors.Payload{
			Type: "sy.validation.crossed_link.global",
			Data: "arc Purge is in Global, so it cannot use channel pt_01",
		}),
		Entry("crossed link at a path", errors.Payload{
			Type: "sy.validation.path",
			Data: `{"error":{"type":"sy.validation.crossed_link",` +
				`"data":"it cannot use channel pt_01"},"path":["0"]}`,
		}),
		Entry("overlap", errors.Payload{
			Type: "sy.validation.overlap",
			Data: "write overlaps with existing data in database",
		}),
	)
	DescribeTable("Should encode a link between two owners as a crossed link",
		func(holderOwner gorp.Target, typ, data string) {
			pld := codec.Encode(gorp.OwnerError{Links: []gorp.CrossedLink{{
				Holder:      gorp.Target{Table: "arc", Key: "1"},
				HolderOwner: holderOwner,
				Target:      gorp.Target{Table: "channel", Key: "2"},
				TargetOwner: gorp.Target{Table: "project", Key: "3"},
				Reference:   "source",
			}}}, false)
			Expect(pld).To(Equal(errors.Payload{Type: typ, Data: data}))
			decoded := codec.Decode(pld)
			Expect(decoded).To(MatchError(data))
			Expect(
				MustBeOK(errors.AsType[gorp.OwnerError](decoded)).Links,
			).To(BeEmpty())
		},
		Entry("of a global record", gorp.Target{},
			"sy.validation.crossed_link.global",
			"arc 1 has no owner and cannot reference channel 2 of project 3 "+
				"through source"),
		Entry("of a record of another project", gorp.Target{Table: "project", Key: "4"},
			"sy.validation.crossed_link",
			"arc 1 belongs to project 4 and cannot reference channel 2 of project 3 "+
				"through source"),
	)
	It(
		"Should encode a refused writer subject of one channel as subject taken",
		func() {
			err := channel.Error{
				Key: 5,
				Err: errors.Wrap(
					control.ErrSubjectTaken,
					"control subject [a]<a> is held",
				),
			}
			pld := codec.Encode(err, false)
			Expect(pld.Type).To(Equal("sy.control.subject_taken"))
			Expect(codec.Decode(pld)).To(SatisfyAll(
				MatchError(control.ErrSubjectTaken),
				MatchError(ContainSubstring("channel <5>")),
			))
		},
	)
	It("Should encode an Arc compile error", func() {
		Expect(codec.Encode(arc.CompileError{}, false).Type).To(Equal("arc"))
	})
	It("Should encode a panic outside the API middleware as an internal error", func() {
		interceptor := fgrpc.RecoveryUnaryServerInterceptor(
			alamos.Instrumentation{},
			fault.Guard{},
		)
		Expect(interceptor(
			context.Background(),
			nil,
			&grpc.UnaryServerInfo{FullMethod: "/test.Service/Method"},
			func(context.Context, any) (any, error) { panic("boom") },
		)).Error().To(WithTransform(
			func(err error) errors.Payload {
				return errors.ParsePayload(status.Convert(err).Message())
			},
			SatisfyAll(
				HaveField("Type", "sy.internal"),
				WithTransform(codec.Decode, MatchError(recovery.ErrPanic)),
			),
		))
	})
	It("Should report a provider's errors as expected", func() {
		Expect(codec.Expected(io.EOF)).To(BeTrue())
		Expect(codec.Expected(errors.New("cat"))).To(BeFalse())
	})
})
