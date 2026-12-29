// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package exit_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/exit"
	"github.com/synnaxlabs/synnax/pkg/driver"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/synnax/pkg/server"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Code", func() {
	DescribeTable(
		"Should map an error to its exit code",
		func(err error, code int) { Expect(exit.Code(err)).To(Equal(code)) },
		Entry("no error", nil, 0),
		Entry(
			"refused data",
			errors.Mark(
				errors.New("Data was last opened by Core 0.61.0"),
				storage.ErrRefused,
			),
			exit.DataRefused,
		),
		Entry(
			"a data folder on a disk that is not connected",
			errors.Mark(errors.New("not there"), installation.ErrDataMissing),
			exit.Failure,
		),
		Entry(
			"a Driver that cannot load",
			errors.Mark(errors.New("GLIBC_2.39 not found"), driver.ErrNotLoaded),
			exit.Unavailable,
		),
		Entry(
			"locked data",
			errors.Mark(errors.New("Failed to acquire lock"), storage.ErrLocked),
			exit.DataLocked,
		),
		Entry(
			"invalid config",
			errors.Mark(errors.New("unknown flag: --bogus"), validate.ErrValidation),
			exit.Config,
		),
		Entry("any other error", errors.New("disk full"), exit.Failure),
	)
})

var _ = Describe("Cause", func() {
	It("Should return nil when there is no error", func() {
		Expect(exit.Cause(nil)).To(BeNil())
	})

	base := func(message string) installation.BaseCause {
		return installation.BaseCause{Message: message}
	}
	DescribeTable("Should sort an error",
		func(err error, want installation.CauseVariant) {
			Expect(
				exit.Cause(err),
			).To(HaveValue(Equal(installation.Cause{Variant: want})))
		},
		Entry(
			"a port that a named program holds",
			errors.Wrap(&server.PortInUseError{Port: 9090, Program: "nginx"}, "serve"),
			installation.PortInUseCause{
				BaseCause: base("serve: port 9090 is in use by nginx"),
				Port:      9090,
				Program:   new("nginx"),
			},
		),
		Entry(
			"a port that an unknown program holds",
			&server.PortInUseError{Port: 80},
			installation.PortInUseCause{
				BaseCause: base("port 80 is in use by another program"),
				Port:      80,
			},
		),
		Entry(
			"a full disk that also refuses the data",
			errors.Mark(ErrDiskFull, storage.ErrRefused),
			installation.DiskFullCause{BaseCause: base(ErrDiskFull.Error())},
		),
		Entry(
			"refused data",
			errors.Mark(errors.New("newer data"), storage.ErrRefused),
			installation.DataRefusedCause{BaseCause: base("newer data")},
		),
		Entry(
			"a data folder on a disk that is not connected",
			errors.Mark(errors.New("not there"), installation.ErrDataMissing),
			installation.DataMissingCause{BaseCause: base("not there")},
		),
		Entry(
			"a Driver that cannot load",
			errors.Mark(errors.New("GLIBC_2.39 not found"), driver.ErrNotLoaded),
			installation.DriverUnavailableCause{
				BaseCause: base("GLIBC_2.39 not found"),
			},
		),
		Entry(
			"locked data",
			errors.Mark(errors.New("lock held"), storage.ErrLocked),
			installation.DataLockedCause{BaseCause: base("lock held")},
		),
		Entry(
			"a bad certificate that is also a bad config",
			errors.Mark(
				errors.Mark(errors.New("expired"), cert.ErrInvalid),
				validate.ErrValidation,
			),
			installation.CertificateInvalidCause{BaseCause: base("expired")},
		),
		Entry(
			"invalid config",
			errors.Mark(errors.New("unknown flag: --bogus"), validate.ErrValidation),
			installation.ConfigInvalidCause{BaseCause: base("unknown flag: --bogus")},
		),
		Entry(
			"any other error",
			errors.New("the network is down"),
			installation.OtherCause{BaseCause: base("the network is down")},
		),
	)
})
