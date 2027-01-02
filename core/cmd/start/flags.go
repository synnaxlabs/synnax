// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package start

import (
	"strings"
	"time"

	"github.com/samber/lo"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/synnaxlabs/synnax/cmd/cert"
	"github.com/synnaxlabs/synnax/cmd/duration"
	"github.com/synnaxlabs/synnax/cmd/listener"
	"github.com/synnaxlabs/synnax/pkg/driver"
	"github.com/synnaxlabs/synnax/pkg/security"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/idempotency"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/telem"
)

// DefaultUsername is the username of the root user when no setting gives another.
const DefaultUsername = "synnax"

// Flag names used for starting a Synnax Core.
const (
	FlagData                = "data"
	FlagMem                 = "mem"
	FlagInsecure            = "insecure"
	FlagFIPS                = "fips"
	FlagUsername            = "username"
	FlagPassword            = "password"
	FlagNoDriver            = "no-driver"
	FlagSlowConsumerTimeout = "slow-consumer-timeout"
	FlagStreamPartSize      = "stream-part-size"
	FlagSessionIdleTimeout  = "session-idle-timeout"
	FlagIdempotencyTTL      = "idempotency-ttl"
	FlagKeyMaxLifetime      = "api-key-max-lifetime"
	FlagHSTSMaxAge          = "hsts-max-age"
	FlagAuthMethods         = "auth-methods"
	// FlagOIDCProviders is read from the config file only. It holds a list of
	// providers, each with a name, issuer, client-id, optional client-secret, optional
	// user-creation-enabled, and optional pictures-disabled.
	FlagOIDCProviders = "oidc-providers"
	// FlagConfigVersion is read from the config file only. It is the format of a
	// service config file. A file with no version comes from an install that wrote
	// every setting, also one that nobody set.
	FlagConfigVersion                = "config-version"
	FlagEnableIntegrations           = "enable-integrations"
	FlagDisableIntegrations          = "disable-integrations"
	FlagTaskOpTimeout                = "task-op-timeout"
	FlagTaskPollInterval             = "task-poll-interval"
	FlagTaskShutdownTimeout          = "task-shutdown-timeout"
	FlagTaskWorkerCount              = "task-worker-count"
	FlagDisableChannelNameValidation = "disable-channel-name-validation"
	FlagStopOnStdinClose             = "stop-on-stdin-close"
	FlagSecretsKey                   = "secrets-key"
	FlagSecretsKeyFile               = "secrets-key-file"
	FlagResetSecretsKey              = "reset-secrets-key"
	FlagSecretsDir                   = "secrets-dir"
	FlagNoUpdateBackup               = "no-update-backup"
	FlagCheckReads                   = "check-reads"
	FlagDiskReserve                  = "disk-reserve"
	FlagNoCompression                = "no-compression"
	FlagBackgroundDiskRate           = "background-disk-rate"
	FlagProfilerPort                 = "profiler-port"
)

const (
	defaultStreamPartSize = 1 << 20
	// defaultDiskReserve is the default of storage.LayerConfig.DiskReserve on a disk of
	// 20 GB or more, in megabytes. It is for the help text only.
	defaultDiskReserve = 1000
)

// ServiceConfigVersion is the FlagConfigVersion that synnax service install writes.
const ServiceConfigVersion = 2

// AddFlags adds the start flags to the given command.
func AddFlags(cmd *cobra.Command) {
	cert.AddFlags(cmd)
	listener.AddFlags(cmd)
	AddDataFlag(cmd)
	flags := cmd.Flags()
	addDriverFlags(flags)
	addStorageFlags(flags)
	addTLSFlags(flags)
	addAuthFlags(flags)
	addSecretFlags(flags)
	addStreamFlags(flags)
	flags.Uint16(
		FlagProfilerPort,
		0,
		"Port on 127.0.0.1 that serves Go profiles to programs on this computer, "+
			"with no login. Zero serves none",
	)
	flags.Bool(
		FlagStopOnStdinClose,
		false,
		"Stop the Core when its standard input closes. For a parent process that manages the Core through a pipe",
	)
	duration.AddFlag(
		flags,
		FlagIdempotencyTTL,
		idempotency.DefaultTTL,
		"Keep the record of a create with an idempotency key for this long, so a "+
			"retry in that time does not create again",
	)
	flags.String(FlagLicenseKey, "", "License key")
	flags.String(
		FlagLicenseFile,
		"",
		"Path to a file containing the license key",
	)
	flags.Bool(
		FlagDisableChannelNameValidation,
		false,
		"Not supported: a true value stops the start",
	)
	lo.Must0(flags.MarkHidden(FlagDisableChannelNameValidation))
}

func addDriverFlags(flags *pflag.FlagSet) {
	flags.Bool(FlagNoDriver, false, "Disable the embedded Driver")
	flags.StringSlice(
		FlagEnableIntegrations,
		nil,
		"Integrations to enable on the embedded Driver ("+
			strings.Join(driver.Integrations(), ", ")+"). It ignores, with a warning, "+
			"one that it does not run on this platform",
	)
	flags.StringSlice(
		FlagDisableIntegrations,
		nil,
		"Integrations to disable on the embedded Driver ("+
			strings.Join(driver.Integrations(), ", ")+"). It ignores, with a warning, "+
			"one that it does not run on this platform",
	)
	duration.AddFlag(
		flags,
		FlagTaskOpTimeout,
		60*time.Second,
		"Duration before reporting stuck task operations in the embedded Driver",
	)
	duration.AddFlag(
		flags,
		FlagTaskPollInterval,
		1*time.Second,
		"Interval between task timeout checks in the embedded Driver",
	)
	duration.AddFlag(
		flags,
		FlagTaskShutdownTimeout,
		30*time.Second,
		"Max time to wait for task workers during embedded Driver shutdown",
	)
	flags.Int(
		FlagTaskWorkerCount,
		4,
		"Number of worker threads for task operations in the embedded Driver (1-64)",
	)
}

func addStorageFlags(flags *pflag.FlagSet) {
	flags.BoolP(FlagMem, "m", false, "Use in-memory storage")
	flags.Bool(
		FlagNoUpdateBackup,
		false,
		"Skip the backup before a new version first opens the data, so a failed "+
			"update cannot be undone",
	)
	flags.Bool(
		FlagCheckReads,
		false,
		"Check each block of stored samples that a read reads against its checksum, "+
			"and fail the read of a damaged block. Without it, a read of a damaged "+
			"block returns wrong data with no error",
	)
	flags.Int64(
		FlagDiskReserve,
		defaultDiskReserve,
		"Free disk space in megabytes at which the Core stops saving telemetry. Live "+
			"values and control go on, and saving starts again once the disk has room. "+
			"Zero never stops it and never warns. The default on a disk under 20 GB is "+
			"5 % of the disk",
	)
	flags.Bool(
		FlagNoCompression,
		false,
		"Leave new telemetry uncompressed on the disk. Compressed telemetry still "+
			"reads. A later start without the flag compresses what this one left. When "+
			"very much telemetry waits, some of it stays uncompressed for good",
	)
	flags.Int64(
		FlagBackgroundDiskRate,
		int64(storage.DefaultBackgroundDiskRate/telem.Megabyte),
		"Most megabytes a second that the background work on stored telemetry reads: "+
			"the compression, and the copies that free the space of deleted "+
			"telemetry. It writes no more than it reads",
	)
}

func addTLSFlags(flags *pflag.FlagSet) {
	flags.BoolP(
		FlagInsecure,
		"i",
		false,
		"Turn off TLS. Users still log in. Do not use it in production",
	)
	flags.Bool(
		cert.FlagAutoCert,
		false,
		"Automatically generate self-signed certificates",
	)
	flags.String(
		flagKeyExchange,
		string(security.KeyExchangeAny),
		"TLS key exchange groups the Core accepts: any (Go defaults), hybrid "+
			"(ML-KEM groups only), or cnsa2 (ML-KEM-1024 groups and "+
			"TLS_AES_256_GCM_SHA384 only)",
	)
	duration.AddFlag(
		flags,
		FlagHSTSMaxAge,
		0,
		"Tell browsers to refuse a connection to the host of the Core without TLS, or "+
			"with a certificate they do not trust, for this long. Zero tells them "+
			"nothing. A lost or replaced certificate can then lock users out",
	)
}

func addAuthFlags(flags *pflag.FlagSet) {
	flags.String(FlagUsername, DefaultUsername, "Username for the admin user")
	flags.String(
		FlagPassword,
		"",
		"Password for the admin user, with 15 to 256 characters. Without it, a "+
			"new Core writes a random password to "+RootPasswordFilename+" in the "+
			"data directory, or prints it to standard error with --mem",
	)
	flags.StringSlice(
		FlagAuthMethods,
		[]string{
			string(auth.MethodPassword),
			string(auth.MethodAPIKey),
			string(auth.MethodOIDC),
		},
		"Login methods the Core accepts (password, api_key, oidc)",
	)
	flags.Bool(
		FlagFIPS,
		false,
		"Refuse password hashes that NIST does not approve: bcrypt and Argon2id",
	)
	duration.AddFlag(
		flags,
		FlagSessionIdleTimeout,
		auth.DefaultIdleTimeout,
		"End a session after this long without a request from its client",
	)
	duration.AddFlag(
		flags,
		FlagKeyMaxLifetime,
		0,
		"Longest lifetime of a new API key. Zero means no limit",
	)
}

func addSecretFlags(flags *pflag.FlagSet) {
	flags.String(
		FlagSecretsKey,
		"",
		"Base64 key that encrypts stored secrets. Prefer the SYNNAX_SECRETS_KEY environment variable",
	)
	flags.String(
		FlagSecretsKeyFile,
		"",
		"File that holds the base64 key that encrypts stored secrets. Defaults to secrets.key in the data directory",
	)
	flags.Bool(
		FlagResetSecretsKey,
		false,
		"Start with the given secrets key when it cannot decrypt the stored secrets and passwords, for a lost key. Clears the value of each stored secret and the password of each user, then sets the root password from the start settings, or generates one when they have none",
	)
	flags.String(
		FlagSecretsDir,
		"",
		"Folder that holds the file secrets of the Core and its embedded Driver",
	)
}

func addStreamFlags(flags *pflag.FlagSet) {
	duration.AddFlag(
		flags,
		FlagSlowConsumerTimeout,
		2500*time.Millisecond,
		"Terminate slow consumers of the relay after this timeout",
	)
	flags.Int(
		FlagStreamPartSize,
		defaultStreamPartSize,
		"Largest message in bytes that a stream sends to a client that asks for "+
			"keep-alives. A larger message goes out in parts",
	)
}

// AddDataFlag adds the flag that names the Core data directory to the given command.
func AddDataFlag(cmd *cobra.Command) {
	cmd.Flags().StringP(
		FlagData,
		"d",
		"synnax-data",
		"Directory where the Core will store its data",
	)
}

// flagKeyExchange sets the TLS key exchange groups that each listener accepts.
const flagKeyExchange = "key-exchange"

const (
	FlagLicenseKey  = "license-key"
	FlagLicenseFile = "license-file"
)
