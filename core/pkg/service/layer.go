// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package service opens and runs the service layer of the Core, which holds every
// service that does not need network awareness.
package service

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"io/fs"
	nethttp "net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/security"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/activity"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/arc/folder"
	arctask "github.com/synnaxlabs/synnax/pkg/service/arc/task"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/service/auth/oidc"
	"github.com/synnaxlabs/synnax/pkg/service/auth/oidc/invite"
	"github.com/synnaxlabs/synnax/pkg/service/auth/password"
	passwordversions "github.com/synnaxlabs/synnax/pkg/service/auth/password/versions"
	"github.com/synnaxlabs/synnax/pkg/service/avatar"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	calcgraph "github.com/synnaxlabs/synnax/pkg/service/calculation/graph"
	"github.com/synnaxlabs/synnax/pkg/service/can"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelsignals "github.com/synnaxlabs/synnax/pkg/service/channel/signals"
	"github.com/synnaxlabs/synnax/pkg/service/channel/tree"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/commit"
	"github.com/synnaxlabs/synnax/pkg/service/control"
	"github.com/synnaxlabs/synnax/pkg/service/core"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat"
	"github.com/synnaxlabs/synnax/pkg/service/file"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/framer/history"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote"
	"github.com/synnaxlabs/synnax/pkg/service/git/unit"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/http"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/idempotency"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/kafka"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/labjack"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/license"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	linkbackup "github.com/synnaxlabs/synnax/pkg/service/link/backup"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication"
	replicationpolicy "github.com/synnaxlabs/synnax/pkg/service/link/replication/policy"
	replicationruntime "github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/logix"
	"github.com/synnaxlabs/synnax/pkg/service/metrics"
	"github.com/synnaxlabs/synnax/pkg/service/modbus"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt"
	"github.com/synnaxlabs/synnax/pkg/service/ni"
	"github.com/synnaxlabs/synnax/pkg/service/node"
	ontology "github.com/synnaxlabs/synnax/pkg/service/ontology/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/opcua"
	pdruntime "github.com/synnaxlabs/synnax/pkg/service/pagerduty"
	"github.com/synnaxlabs/synnax/pkg/service/panel"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/project/bundle"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktask "github.com/synnaxlabs/synnax/pkg/service/rack/task"
	"github.com/synnaxlabs/synnax/pkg/service/rack/update"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/ranger/configuration"
	"github.com/synnaxlabs/synnax/pkg/service/ranger/metadata"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/retention"
	retentionruntime "github.com/synnaxlabs/synnax/pkg/service/retention/runtime"
	"github.com/synnaxlabs/synnax/pkg/service/rtsp"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/secret/grant"
	"github.com/synnaxlabs/synnax/pkg/service/serial"
	"github.com/synnaxlabs/synnax/pkg/service/setup"
	"github.com/synnaxlabs/synnax/pkg/service/sift"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/table"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	taskconfig "github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/synnax/pkg/service/task/move"
	"github.com/synnaxlabs/synnax/pkg/service/task/provision"
	"github.com/synnaxlabs/synnax/pkg/service/tcp"
	"github.com/synnaxlabs/synnax/pkg/service/text"
	"github.com/synnaxlabs/synnax/pkg/service/udp"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/synnax/pkg/service/video"
	"github.com/synnaxlabs/synnax/pkg/service/view"
	"github.com/synnaxlabs/synnax/pkg/service/websocket"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	xio "github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/lifetime"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/service"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/types"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
	"golang.org/x/sync/errgroup"
)

// LayerConfig is the configuration for opening the service layer. See fields for
// details on defining the configuration.
type LayerConfig struct {
	// Security provides TLS certificates and encryption keys for the service layer.
	//
	// [REQUIRED]
	Security security.Provider
	// CA reads the CA certificates of the Core, whose expiry the certificate service
	// reports.
	//
	// [OPTIONAL] - Nil in insecure mode.
	CA *cert.Loader
	// Listeners are the listeners of the Core that serve TLS, whose certificates'
	// expiry the certificate service reports.
	//
	// [OPTIONAL] - Empty in insecure mode.
	Listeners []certificate.Listener
	// Distribution is the underlying distribution layer.
	//
	// [REQUIRED]
	Distribution *distribution.Layer
	// Storage is the storage layer. The channel service stores channels in its
	// time-series database, and the metrics report its disk usage.
	//
	// [REQUIRED]
	Storage *storage.Layer
	// ErrorHandler gets each storage error that a service survives and no call
	// returns. It must not block.
	//
	// [OPTIONAL] - Defaults to a log of the error by the service that survives it.
	ErrorHandler func(error)
	// RootCredentials are the credentials for the root user. If provided, the root
	// user will be provisioned during service layer initialization. An empty password
	// keeps the stored one. When no password holds the username, the layer generates a
	// random password and gives it to RootPasswordFile or ReportRootPassword.
	//
	// [OPTIONAL]
	RootCredentials auth.Credentials
	// RootPasswordFile is the file that gets the root password that the layer
	// generates. Only the OS user of the Core can read it. RootPasswordFile or
	// ReportRootPassword is required when RootCredentials has a username and no
	// password.
	//
	// [OPTIONAL]
	RootPasswordFile string
	// ReportRootPassword gets the root password that the layer generates. The layer
	// calls it only when RootPasswordFile is empty, and fails to open when it returns
	// an error.
	//
	// [OPTIONAL]
	ReportRootPassword func(password string) error
	// FIPS refuses password hashes that NIST does not approve: bcrypt and Argon2id.
	//
	// [OPTIONAL] - Defaults to false.
	FIPS *bool
	// WeakPasswordHashes makes each new password hash take the least work its
	// algorithm allows, so specs that hash many passwords run fast. A weak hash is easy
	// to crack, so a Core never sets it.
	//
	// [OPTIONAL] - Defaults to false.
	WeakPasswordHashes *bool
	// SessionIdleTimeout ends a session that no request has used for this long.
	//
	// [OPTIONAL] - Defaults to 7 days.
	SessionIdleTimeout time.Duration
	// IdempotencyTTL is how long the Core keeps the record of a create that carried an
	// idempotency key.
	//
	// [OPTIONAL] - Defaults to idempotency.DefaultTTL.
	IdempotencyTTL time.Duration
	// APIKeyMaxLifetime is the longest lifetime of an API key that a client creates.
	//
	// [OPTIONAL] - Defaults to zero, which means no limit.
	APIKeyMaxLifetime time.Duration
	// AuthMethods are the login methods the Core accepts.
	//
	// [OPTIONAL] - Defaults to every method.
	AuthMethods []auth.Method
	// OIDCProviders are the OpenID Connect providers users log in through. The Core
	// accepts the oidc method only when at least one is set.
	//
	// [OPTIONAL] - Defaults to none.
	OIDCProviders []oidc.Provider
	// License configures the license service. The layer supplies its DB and
	// instrumentation.
	//
	// [OPTIONAL] - Defaults to the license service defaults.
	License license.ServiceConfig
	// SecretsKey protects the value of every stored secret. It encrypts the random data
	// key that encrypts each value.
	//
	// [REQUIRED]
	SecretsKey secret.EncryptionKey
	// SecretsKeyResetAllowed lets the layer start with a SecretsKey that cannot decrypt
	// the data that an earlier start encrypted. The layer then clears the value of each
	// stored secret and the hash of each password, and keeps their records. When
	// SecretsKey decrypts that data, the layer logs a warning and resets nothing. A
	// restore can allow the same for one start, with secret.AllowReset.
	//
	// [OPTIONAL] - Defaults to false.
	SecretsKeyResetAllowed bool
	// SecretsDir is the folder that holds the file secrets of the Core's rack. Empty
	// when the Core has none.
	//
	// [OPTIONAL]
	SecretsDir string
	// EmbeddedDriverDisabled is true when the Core runs without its embedded Driver.
	//
	// [OPTIONAL] - Defaults to false.
	EmbeddedDriverDisabled bool
	// Instrumentation is for logging, tracing, metrics, etc.
	//
	// [OPTIONAL] - Defaults to noop instrumentation.
	alamos.Instrumentation
}

var _ config.Config[LayerConfig] = LayerConfig{}

// Override implements config.Config.
func (c LayerConfig) Override(other LayerConfig) LayerConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.Distribution = override.Nil(c.Distribution, other.Distribution)
	c.Security = override.Nil(c.Security, other.Security)
	c.CA = override.Nil(c.CA, other.CA)
	c.Listeners = override.Slice(c.Listeners, other.Listeners)
	c.Storage = override.Nil(c.Storage, other.Storage)
	c.ErrorHandler = override.Nil(c.ErrorHandler, other.ErrorHandler)
	c.RootCredentials = override.Zero(c.RootCredentials, other.RootCredentials)
	c.RootPasswordFile = override.String(c.RootPasswordFile, other.RootPasswordFile)
	c.ReportRootPassword = override.Nil(c.ReportRootPassword, other.ReportRootPassword)
	c.FIPS = override.Nil(c.FIPS, other.FIPS)
	c.WeakPasswordHashes = override.Nil(
		c.WeakPasswordHashes,
		other.WeakPasswordHashes,
	)
	c.SessionIdleTimeout = override.Numeric(
		c.SessionIdleTimeout,
		other.SessionIdleTimeout,
	)
	c.IdempotencyTTL = override.Numeric(c.IdempotencyTTL, other.IdempotencyTTL)
	c.APIKeyMaxLifetime = override.Numeric(c.APIKeyMaxLifetime, other.APIKeyMaxLifetime)
	c.AuthMethods = override.Slice(c.AuthMethods, other.AuthMethods)
	c.OIDCProviders = override.Slice(c.OIDCProviders, other.OIDCProviders)
	c.License = c.License.Override(other.License)
	c.EmbeddedDriverDisabled = override.If(
		c.EmbeddedDriverDisabled,
		other.EmbeddedDriverDisabled,
		other.EmbeddedDriverDisabled,
	)
	c.SecretsKey = override.If(
		c.SecretsKey,
		other.SecretsKey,
		other.SecretsKey != secret.EncryptionKey{},
	)
	c.SecretsDir = override.String(c.SecretsDir, other.SecretsDir)
	c.SecretsKeyResetAllowed = c.SecretsKeyResetAllowed || other.SecretsKeyResetAllowed
	return c
}

// Validate implements config.Config.
func (c LayerConfig) Validate() error {
	v := validate.New()
	v.NotNil("distribution", c.Distribution)
	v.NotNil("storage", c.Storage)
	v.NotNil("security", c.Security)
	v.Ternary("secrets_key", c.SecretsKey == secret.EncryptionKey{}, "required")
	v.Ternary(
		"root_password_file",
		c.RootCredentials.Username != "" &&
			c.RootCredentials.Password == "" &&
			c.RootPasswordFile == "" &&
			c.ReportRootPassword == nil,
		"required when the root credentials have no password and there is no "+
			"report_root_password",
	)
	for _, m := range c.AuthMethods {
		v.Ternaryf("auth_methods", !m.IsValid(), "unknown method %q", m)
	}
	return v.Error()
}

// passwordDataKeyKey is where the DB stores the data key that encrypts each password
// hash.
const passwordDataKeyKey = "sy_password_data_key"

// startReset starts a reset of the secrets key when the config or a restore allows one
// and SecretsKey does not open the stored data. It reports whether a reset is pending,
// also one that an earlier start did not finish.
func (c LayerConfig) startReset(ctx context.Context) (pending bool, err error) {
	db := c.Distribution.DB
	allowed, err := secret.ResetAllowed(db)
	if err != nil {
		return false, err
	}
	if allowed || c.SecretsKeyResetAllowed {
		if err = secret.ResetEncryptionKey(
			ctx,
			db,
			c.SecretsKey,
			passwordDataKeyKey,
		); err != nil {
			return false, err
		}
	}
	if pending, err = secret.ResetPending(db); err != nil {
		return false, err
	}
	if pending {
		c.L.Warn("the secrets key was reset, so the Core clears the value of each " +
			"stored secret and the password of each user")
	} else if c.SecretsKeyResetAllowed {
		c.L.Warn("the secrets key opens the stored secrets and passwords, so the " +
			"Core resets nothing. Remove --reset-secrets-key")
	}
	return pending, nil
}

// Layer contains all relevant services within the Synnax service layer.
// The service layer wraps the distribution layer to provide the core services of
// synnax that do not require network awareness.
type Layer struct {
	// IdempotencySecret is the key that the API hashes each keyed create with. It is
	// derived from LayerConfig.SecretsKey, so it stays the same across restarts.
	IdempotencySecret []byte
	// IdempotencySeal seals what a keyed create stores to replay its response, such as
	// the secret of a new API key. Its key is derived from LayerConfig.SecretsKey apart
	// from IdempotencySecret, so a sealed value stays readable across restarts.
	IdempotencySeal cipher.AEAD
	// Idempotency deletes the records of keyed creates once they expire.
	Idempotency *idempotency.Sweeper
	// Group is for grouping related resources.
	Group *group.Service
	// User is the service for registering and retrieving information about users.
	User *user.Service
	// Core names the Core and backs it up.
	Core *core.Service
	// Avatar makes and stores the pictures of users.
	Avatar *avatar.Service
	// RBAC implements role-based access control for users.
	RBAC *rbac.Service
	// Password stores passwords and checks proofs of them.
	Password *password.Service
	// RootPasswordGenerated is true when OpenLayer generated the root password, so the
	// RootPasswordFile of its config, if any, holds a new one.
	RootPasswordGenerated bool
	// APIKey stores API keys and checks proofs of them.
	APIKey *apikey.Service
	// Invite stores one-time invites that link a provider account to a user.
	Invite *invite.Service
	// OIDC stores provider links and checks proofs of provider accounts.
	OIDC *oidc.Service
	// Auth logs subjects in and checks the session tokens their requests carry.
	Auth *auth.Service
	// Ranger is for working with ranges.
	Ranger *ranger.Service
	// RangeMetadata stores the metadata pairs of ranges.
	RangeMetadata *metadata.Service
	// Project is for working with Projects.
	Project *project.Service
	// Link stores the links of this Core to other Cores.
	Link *link.Service
	// LinkBackup keeps the backups of linked Cores.
	LinkBackup *linkbackup.Service
	// Replication is for working with the rules that say what the linked Cores get a
	// copy of.
	Replication *replication.Service
	// ReplicationPolicy holds which channels of the linked Cores this Core keeps a copy
	// of, and brings that to them.
	ReplicationPolicy *replicationpolicy.Service
	// ReplicationRuntime makes those copies.
	ReplicationRuntime *replicationruntime.Runtime
	// Commit is for working with the commit that each unit last applied.
	Commit *commit.Service
	// RangeConfiguration attaches the configuration of the Core to ranges.
	RangeConfiguration *configuration.Service
	// Git is for working with the Git repository of the Core.
	Git *git.Service
	// GitRemote keeps which Git repository the Core follows, and fetches it.
	GitRemote *remote.Service
	// Retention is for working with the rules that say how long to keep telemetry.
	Retention *retention.Service
	// RetentionRuntime works out what the retention rules delete, and deletes it each
	// hour.
	RetentionRuntime *retentionruntime.Service
	// GitUnit says how far each project, and the Global tier, is behind Git.
	GitUnit *unit.Service
	// Bundle exports and imports projects as bundles.
	Bundle *bundle.Service
	// Schematic is for working with schematic visualizations.
	Schematic *schematic.Service
	// LinePlot is for working with line plot visualizations.
	LinePlot *lineplot.Service
	// ICD is for working with interface control documents.
	ICD *icd.Service
	// Log is for working with log visualizations.
	Log *log.Service
	// Video is for working with video views.
	Video *video.Service
	// Table is for working with table visualizations.
	Table *table.Service
	// Panel is for working with Panels.
	Panel *panel.Service
	// Label is for working with user-defined labels that can be attached to various
	// data structures within Synnax.
	Label *label.Service
	// Color stores named colors.
	Color *color.Service
	// Enumeration stores enumerations.
	Enumeration *enumeration.Service
	// Scale stores the scales of sensors.
	Scale *scale.Service
	// Text stores text styles.
	Text *text.Service
	Rack *rack.Service
	// RackUpdate holds the updates of the standalone Drivers.
	RackUpdate *update.Service
	Task       *task.Service
	Device     *device.Service
	// NI owns the NI chassis, devices, and stored configuration records of the NI task
	// types.
	NI *ni.Service
	// OPCUA owns the OPC UA servers and the stored configuration records of the OPC UA
	// task types.
	OPCUA *opcua.Service
	// LabJack owns the LabJack devices and the stored configuration records of the
	// LabJack task types.
	LabJack *labjack.Service
	// Logix owns the Allen-Bradley Logix controllers and the stored configuration
	// records of the Logix task types.
	Logix *logix.Service
	// Modbus owns the Modbus servers and the stored configuration records of the
	// Modbus task types.
	Modbus *modbus.Service
	// EtherCAT owns the EtherCAT masters, slaves, and stored configuration records of
	// the EtherCAT task types.
	EtherCAT *ethercat.Service
	// HTTP owns the HTTP servers and the stored configuration records of the HTTP task
	// types.
	HTTP *http.Service
	// Kafka owns the Kafka clusters and the stored configuration records of the Kafka
	// task types.
	Kafka *kafka.Service
	// Serial owns the stored configuration records of the serial task types.
	Serial *serial.Service
	// TCP owns the stored configuration records of the TCP task types.
	TCP *tcp.Service
	// UDP owns the stored configuration records of the UDP task types.
	UDP *udp.Service
	// CAN owns the stored configuration records of the CAN task types.
	CAN *can.Service
	// WebSocket owns the WebSocket servers and the stored configuration records of the
	// WebSocket task types.
	WebSocket *websocket.Service
	// TaskStopper stops running tasks ahead of a delete or a replace.
	TaskStopper *task.Stopper
	// TaskProvision makes the channels that the configs of tasks leave out.
	TaskProvision *provision.Service
	// TaskMove puts the channels of tasks at other addresses.
	TaskMove *move.Service
	// Activity finds what a stop of the Core interrupts.
	Activity *activity.Service
	// Setup finds whether the first setup is left.
	Setup *setup.Service
	// ArcTask owns the stored configuration records of the arc task type.
	ArcTask *arctask.Service
	// RackTask owns the stored configuration records of the rack_status task type.
	RackTask *racktask.Service
	// PagerDuty owns the stored configuration records of the pagerduty_alert task
	// type.
	PagerDuty *pdruntime.Service
	// mqttFactory runs the connections of the MQTT tasks.
	mqttFactory *mqtt.Factory
	// MQTT owns the MQTT brokers and the stored configuration records of the MQTT task
	// types.
	MQTT *mqtt.Service
	// RTSP owns the RTSP cameras and the stored configuration records of the RTSP task
	// types.
	RTSP *rtsp.Service
	// Sift owns the Sift environments and the stored configuration records of the Sift
	// task types.
	Sift *sift.Service
	// File owns the stored configuration records of the file browser task type.
	File *file.Service
	// Framer is for reading, writing, and streaming frames of telemetry from channels.
	Framer *framer.Service
	// Channel is the highest-level channel service and owns calculated channel
	// behavior.
	Channel *channel.Service
	// Calculation stores the calculation of each calculated channel.
	Calculation *calculation.Service
	// Tree makes the edits of the channel tree.
	Tree *tree.Service
	// Control reads the control state of channels and publishes every transfer on the
	// control channel.
	Control *control.Service
	// License holds the Core's license and gates the API on it.
	License *license.Service
	// Arc is used for validating, saving, and executing arc automations.
	Arc *arc.Service
	// TaskHolders names the tables whose records stand for a task.
	TaskHolders *taskconfig.Holders
	// TaskPoints finds where a task uses each of its channels.
	TaskPoints taskconfig.PointsFunc
	// Metrics is used for collecting host machine metrics and publishing them over
	// channels
	Metrics *metrics.Service
	// Status is used for tracking the statuses
	Status *status.Service
	// View is used for managing views
	View *view.Service
	// Grant stores the grants that let a rack read secrets.
	Grant *grant.Service
	// Secret stores the hidden values that devices and tasks connect with.
	Secret *secret.Service
	// Certificate stores certificates and reports their expiry.
	Certificate *certificate.Service
	// ImEx is the central import/export registry.
	ImEx *imex.Service
	// Impact plans each delete of records and applies it with the caller's picks.
	Impact *impact.Service
	// Node serves the host node of the Core as a resource.
	Node *node.Service
	// Resource searches and names records of every type.
	Resource *resource.Service
	// Driver is the Go task executor that handles in-process task lifecycle.
	Driver *driver.Driver
	// Signals propagates changes to distribution and service layer data structures
	// through free channels in Synnax.
	Signals *signals.Provider
	// siftFactory runs the Sift uploads, which outlive the tasks that claim them.
	siftFactory *sift.Factory
	// History publishes the history changes of the channels stored on the Core.
	History *history.Publisher
	// closer is for properly shutting down the service layer.
	closer xio.MultiCloser
	// guard orders Run against Close.
	guard lifetime.Guard
}

// Start starts the lifetimes of the Layer on s, nested in ctx: the services, the tasks
// of the Driver, and the Driver. The tasks outlive the Driver, so that each one can
// finish its work when the Driver stops it. The closer of the services closes the
// Layer. Start returns the context of the services, for a lifetime that uses them.
func (l *Layer) Start(ctx context.Context, s *lifetime.Stack) context.Context {
	serviceLife := s.Go(ctx, "service", l.Run, l.Close)
	tasksLife := s.Go(serviceLife, "driver tasks", l.Driver.RunTasks, nil)
	s.Go(tasksLife, "driver", l.Driver.Run, l.Driver.StopTasks)
	return serviceLife
}

// AwaitReady waits until the services that Start runs on s can take clients. It returns
// false when ctx ends or a lifetime of s fails first.
func (l *Layer) AwaitReady(ctx context.Context, s *lifetime.Stack) bool {
	return s.Await(ctx, l.Driver.Ready(), l.Signals.Ready())
}

// Run runs the goroutines of the services in the Layer until ctx ends or one of them
// fails, then waits for all of them to stop and returns the first error. A second Run,
// or a Run after Close, returns an error.
func (l *Layer) Run(ctx context.Context) error {
	if err := l.guard.Begin(); err != nil {
		return err
	}
	defer l.guard.End()
	g, ctx := errgroup.WithContext(ctx)
	g.Go(func() error { return l.Channel.Run(ctx) })
	g.Go(func() error { return l.Signals.Run(ctx) })
	g.Go(func() error { return l.History.Run(ctx) })
	g.Go(func() error { return l.Auth.Run(ctx) })
	g.Go(func() error { return l.OIDC.Run(ctx) })
	g.Go(func() error { return l.Avatar.Run(ctx) })
	g.Go(func() error { return l.Idempotency.Run(ctx) })
	g.Go(func() error { return l.License.Run(ctx) })
	g.Go(func() error { return l.Certificate.Run(ctx) })
	g.Go(func() error { return l.Rack.Run(ctx) })
	g.Go(func() error { return l.mqttFactory.Run(ctx) })
	g.Go(func() error { return l.Metrics.Run(ctx) })
	g.Go(func() error { return l.Framer.Run(ctx) })
	g.Go(func() error { return l.Arc.Run(ctx) })
	g.Go(func() error { return l.siftFactory.Run(ctx) })
	g.Go(func() error { return l.Link.Run(ctx) })
	g.Go(func() error { return l.LinkBackup.Run(ctx) })
	g.Go(func() error { return l.ReplicationRuntime.Run(ctx) })
	g.Go(func() error { return l.ReplicationPolicy.Run(ctx) })
	g.Go(func() error { return l.RetentionRuntime.Run(ctx) })
	g.Go(func() error { return l.GitRemote.Run(ctx) })
	g.Go(func() error { return l.GitUnit.Run(ctx) })
	return g.Wait()
}

// Close shuts down the service layer, returning any error encountered. Call it after
// Run and the runs of the Driver return: while one of them runs, Close returns an
// error.
func (l *Layer) Close(context.Context) error {
	if first, err := l.guard.Close(); !first || err != nil {
		return err
	}
	return l.closer.Close()
}

func revokePasswordSessions(
	ctx context.Context,
	db *gorp.DB,
	passwords *password.Service,
	sessions *auth.Service,
	subject resource.ID,
) error {
	return db.WithTx(ctx, func(tx gorp.Tx) error {
		var p password.Password
		if err := passwords.NewRetrieve().
			Where(password.MatchSubjects(subject)).
			Entry(&p).
			Exec(ctx, tx); err != nil {
			return errors.Wrap(err, "load the root password")
		}
		return sessions.NewWriter(tx).RevokeCredential(
			ctx,
			auth.EndReasonPasswordChanged,
			p.Key,
		)
	})
}

// OpenLayer opens the service layer using the provided configurations. Later
// configurations override the fields set in previous ones. If the configuration is
// invalid, or any services fail to open, OpenLayer returns a nil layer and an error. If
// the returned error is nil, the Layer must be closed by calling Close after use.
func OpenLayer(ctx context.Context, cfgs ...LayerConfig) (l *Layer, err error) {
	cfg, err := config.New(LayerConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	var secretsFolder fs.FS
	if cfg.SecretsDir != "" {
		if secretsFolder, err = openSecretsFolder(cfg.SecretsDir); err != nil {
			return nil, err
		}
	}
	resetPending, err := cfg.startReset(ctx)
	if err != nil {
		return nil, err
	}
	// A wrong secrets key must fail before any service stores data under it, such as
	// the data key of the password hashes.
	if err = secret.CheckEncryptionKey(
		ctx,
		cfg.Distribution.DB,
		cfg.SecretsKey,
	); err != nil {
		return nil, err
	}
	l = &Layer{}
	if l.IdempotencySecret, err = hkdf.Key(
		sha256.New,
		cfg.SecretsKey[:],
		nil,
		"synnax idempotency",
		sha256.Size,
	); err != nil {
		return nil, err
	}
	sealKey, err := hkdf.Key(
		sha256.New,
		cfg.SecretsKey[:],
		nil,
		"synnax idempotency seal",
		32,
	)
	if err != nil {
		return nil, err
	}
	sealBlock, err := aes.NewCipher(sealKey)
	if err != nil {
		return nil, err
	}
	if l.IdempotencySeal, err = cipher.NewGCMWithRandomNonce(sealBlock); err != nil {
		return nil, err
	}
	if l.Idempotency, err = idempotency.NewSweeper(idempotency.SweeperConfig{
		Instrumentation: cfg.Child("idempotency"),
		DB:              cfg.Distribution.DB,
		TTL:             cfg.IdempotencyTTL,
	}); err != nil {
		return nil, err
	}
	unwind, ok := service.NewOpener(ctx, &l.closer)
	defer func() { err = unwind(err) }()
	// The migrations of the tables below read the ontology of an upgraded store, and
	// ontologyDropMigration deletes it once they have run.
	if err = ontology.Migrate(
		ctx,
		cfg.Distribution.DB,
		cfg.Child("ontology"),
	); !ok(err, nil) {
		return nil, err
	}
	if l.Group, err = group.OpenService(ctx, group.ServiceConfig{
		Instrumentation: cfg.Child("group"),
		DB:              cfg.Distribution.DB,
		// The services of the members open after the group service, so the hook reads
		// them when it runs.
		MoveMembers: func(
			ctx context.Context,
			tx gorp.Tx,
			groups []group.Key,
			top *resource.ID,
		) error {
			for _, move := range []group.MoveMembers{
				l.Schematic.MoveGroups,
				l.LinePlot.MoveGroups,
				l.Log.MoveGroups,
				l.Video.MoveGroups,
				l.Table.MoveGroups,
				l.Color.MoveGroups,
				l.Channel.MoveGroups,
				l.Schematic.Symbol.MoveGroups,
			} {
				if err := move(ctx, tx, groups, top); err != nil {
					return err
				}
			}
			return nil
		},
		NameRules: map[resource.Type]group.NameRule{
			resource.TypeChannel: channel.CheckFolderName,
		},
		// The channel and retention services open after the group service, so the hook
		// reads them when it runs.
		DeleteMembers: map[resource.Type]group.DeleteMembers{
			resource.TypeChannel: func(
				ctx context.Context,
				tx gorp.Tx,
				groups []group.Key,
			) error {
				if err := l.Retention.NewWriter(tx).
					DeleteGroups(ctx, groups...); err != nil {
					return err
				}
				return l.Channel.NewWriter(tx).DeleteTombstones(ctx, groups...)
			},
		},
		Builtins: []group.Key{color.SeriesPalette},
	}); !ok(err, l.Group) {
		return nil, err
	}
	if l.Node, err = node.NewService(node.ServiceConfig{
		Instrumentation: cfg.Child("node"),
		Host:            cfg.Distribution.Host,
	}); !ok(err, nil) {
		return nil, err
	}
	if l.Label, err = label.OpenService(ctx, label.ServiceConfig{
		Instrumentation: cfg.Child("label"),
		DB:              cfg.Distribution.DB,
	}); !ok(err, l.Label) {
		return nil, err
	}
	if l.Color, err = color.OpenService(ctx, color.ServiceConfig{
		Instrumentation: cfg.Child("color"),
		DB:              cfg.Distribution.DB,
		Group:           l.Group,
	}); !ok(err, l.Color) {
		return nil, err
	}
	if l.Enumeration, err = enumeration.OpenService(ctx, enumeration.ServiceConfig{
		Instrumentation: cfg.Child("enumeration"),
		DB:              cfg.Distribution.DB,
	}); !ok(err, l.Enumeration) {
		return nil, err
	}
	if l.Scale, err = scale.OpenService(ctx, scale.ServiceConfig{
		Instrumentation: cfg.Child("scale"),
		DB:              cfg.Distribution.DB,
	}); !ok(err, l.Scale) {
		return nil, err
	}
	if l.Text, err = text.OpenService(ctx, text.ServiceConfig{
		Instrumentation: cfg.Child("text"),
		DB:              cfg.Distribution.DB,
	}); !ok(err, l.Text) {
		return nil, err
	}
	if l.Status, err = status.OpenService(
		ctx,
		status.ServiceConfig{
			Instrumentation: cfg.Child("status"),
			DB:              cfg.Distribution.DB,
		},
	); !ok(err, l.Status) {
		return nil, err
	}
	if l.License, err = license.OpenService(ctx, cfg.License, license.ServiceConfig{
		Instrumentation: cfg.Child("license"),
		DB:              cfg.Distribution.DB.KV(),
	}); !ok(err, l.License) {
		return nil, err
	}
	l.TaskHolders = taskconfig.NewHolders(arc.DriftTable)
	policies := channelPolicies(l.TaskHolders)
	// The calculation graph changes data types on a goroutine of its own from the time
	// it opens, which is before the line plot service opens.
	var linePlots linePlotHandoff
	var taskConfigs taskconfig.Registry
	if l.Channel, err = channel.OpenService(ctx, channel.ServiceConfig{
		Instrumentation: cfg.Child("channel"),
		Channel:         cfg.Distribution.Channel,
		TS:              cfg.Storage.TS,
		Framer:          cfg.Distribution.Framer,
		DB:              cfg.Distribution.DB,
		HostKey:         cfg.Distribution.Identity.HostKey,
		Limit:           l.License.CheckChannelLimit,
		Retargets:       policies.Retargets,
		Status:          l.Status,
		Group:           l.Group,
		Computes: func(u channel.Use) bool {
			return u.Holder.Table == string(resource.TypeCalculation) &&
				u.Direction == channel.DirectionWrite
		},
		DataTypeChanged: func(
			ctx context.Context,
			tx gorp.Tx,
			key channel.Key,
			_ telem.DataType,
		) error {
			svc := linePlots.get(key)
			if svc == nil {
				return nil
			}
			return gorp.Derive(tx, func() error {
				return svc.NewWriter(tx).SyncKinds(ctx, key)
			})
		},
		// No writer with units, no heal, and no API call runs before the schematics,
		// the tables, the line plots, the calculations, and the Arcs are open.
		UnitsLabeled: func(
			ctx context.Context,
			tx gorp.Tx,
			labels map[channel.Key]channel.UnitLabel,
			keep func(holder gorp.Target) bool,
		) error {
			return gorp.Derive(tx, func() error {
				return adoptUnits(
					ctx, tx, labels, keep, l.Schematic, l.Table, l.LinePlot, l.Arc,
					l.Calculation,
				)
			})
		},
		Outputs: func(ctx context.Context, snap gorp.Snapshot) (channel.Keys, error) {
			return l.Calculation.Written(ctx, snap)
		},
		DeviceChannels: func(
			ctx context.Context,
			snap gorp.Snapshot,
			devices []resource.ID,
		) (channel.Keys, error) {
			return taskConfigs.DeviceChannels(ctx, cfg.Distribution.DB, snap, devices)
		},
	}); !ok(err, l.Channel) {
		return nil, err
	}
	if l.Calculation, err = calculation.OpenService(ctx, calculation.ServiceConfig{
		Instrumentation: cfg.Child("calculation"),
		DB:              cfg.Distribution.DB,
		Channel:         l.Channel,
	}); !ok(err, l.Calculation) {
		return nil, err
	}
	// The graph writes the statuses of calculations as it opens, so their records and
	// statuses move first.
	if err = gorp.Migrate(ctx, gorp.MigrateConfig{
		Instrumentation: cfg.Child("composition"),
		DB:              cfg.Distribution.DB,
		Namespace:       "Composition",
		Migrations: []gorp.Migration{
			l.Calculation.Migration(
				l.Status,
				cfg.Distribution.Channel.IssuedAtFirstOpen,
			),
			metadata.ChannelMigration(l.Channel),
			folder.ChannelMigration(l.Channel),
		},
	}); !ok(err, nil) {
		return nil, err
	}
	channelGraph, err := calcgraph.Open(ctx, calcgraph.Config{
		Instrumentation: cfg.Child("channel.calculation.graph"),
		DB:              cfg.Distribution.DB,
		Channel:         l.Channel,
		Calculation:     l.Calculation,
		Status:          l.Status,
		Group:           l.Group,
	})
	if !ok(err, channelGraph) {
		return nil, err
	}
	if l.Signals, err = signals.New(signals.Config{
		DB:              cfg.Distribution.DB,
		Channel:         l.Channel,
		Framer:          cfg.Distribution.Framer,
		Instrumentation: cfg.Child("signals"),
	}); !ok(err, l.Signals) {
		return nil, err
	}
	if l.Framer, err = framer.OpenService(
		ctx,
		framer.ServiceConfig{
			Instrumentation: cfg.Child("framer"),
			DB:              cfg.Distribution.DB,
			Framer:          cfg.Distribution.Framer,
			Channel:         l.Channel,
			Calculation:     l.Calculation,
			ChannelGraph:    channelGraph,
			Reserved:        l.Signals.Publishes,
		},
	); !ok(err, l.Framer) {
		return nil, err
	}
	if err = l.Signals.PublishTable(
		ctx,
		channelsignals.TableConfig(l.Channel),
	); !ok(err, nil) {
		return nil, err
	}
	if err = l.Signals.PublishActions(
		ctx,
		signals.ActionConfig[channel.Key, channel.Action]{
			Name:        "sy_channel_action_set",
			Actions:     l.Channel.Actions(),
			Resource:    channel.ResourceID,
			BatchChecks: l.Calculation.ChannelBatchChecks,
		},
	); !ok(err, nil) {
		return nil, err
	}
	if l.History, err = history.NewPublisher(ctx, history.Config{
		Instrumentation: cfg.Child("history"),
		DB:              cfg.Distribution.DB,
		Framer:          cfg.Distribution.Framer,
		Calculation:     l.Calculation,
		Channel:         l.Channel,
		Signals:         l.Signals,
	}); !ok(err, l.History) {
		return nil, err
	}
	if closer, err := l.Signals.PublishJSON(
		ctx,
		signals.JSONPublisherConfig[string]{
			Observable: l.License,
			SetName:    license.SetChannelName,
		},
	); !ok(err, closer) {
		return nil, err
	}
	if err = l.Signals.PublishTable(
		ctx,
		signals.TableConfig[group.Key, *group.Group]{
			Changes:  l.Group.Changes,
			Resource: group.ResourceID,
		},
	); !ok(err, nil) {
		return nil, err
	}
	if err = l.Signals.PublishActions(
		ctx,
		signals.ActionConfig[group.Key, group.Action]{
			Name:     "sy_group_action_set",
			Actions:  l.Group.Actions(),
			Resource: group.ResourceID,
		},
	); !ok(err, nil) {
		return nil, err
	}
	if err = l.Signals.PublishTable(
		ctx,
		signals.TableConfig[label.Key, *label.Label]{
			Changes:  l.Label.Changes,
			Resource: label.ResourceID,
		},
	); !ok(err, nil) {
		return nil, err
	}
	if err = l.Signals.PublishActions(
		ctx,
		signals.ActionConfig[label.Key, label.Action]{
			Name:     "sy_label_action_set",
			Actions:  l.Label.Actions(),
			Resource: label.ResourceID,
		},
	); !ok(err, nil) {
		return nil, err
	}
	if err = l.Signals.PublishTable(
		ctx,
		signals.TableConfig[color.Key, *color.Named]{
			SetName:    "sy_color_set",
			DeleteName: "sy_color_delete",
			Changes:    l.Color.Changes,
			Resource:   color.ResourceID,
		},
	); !ok(err, nil) {
		return nil, err
	}
	if err = l.Signals.PublishActions(
		ctx,
		signals.ActionConfig[color.Key, color.Action]{
			Name:     "sy_color_action_set",
			Actions:  l.Color.Actions(),
			Resource: color.ResourceID,
		},
	); !ok(err, nil) {
		return nil, err
	}
	if err = l.Signals.PublishTable(
		ctx,
		signals.TableConfig[calculation.Key, *calculation.Calculation]{
			SetName:    "sy_calculation_set",
			DeleteName: "sy_calculation_delete",
			Changes:    l.Calculation.Changes,
			Resource:   calculation.ResourceID,
			SetCheck: func(
				c *calculation.Calculation,
			) func(allowed func(resource.ID) bool) bool {
				return l.Calculation.Readable(*c)
			},
			DeleteChecks: l.Calculation.DeleteChecks,
		},
	); !ok(err, nil) {
		return nil, err
	}
	if err = l.Signals.PublishActions(
		ctx,
		signals.ActionConfig[calculation.Key, calculation.Action]{
			Name:        "sy_calculation_action_set",
			Actions:     l.Calculation.Actions(),
			Resource:    calculation.ResourceID,
			BatchChecks: l.Calculation.BatchChecks,
		},
	); !ok(err, nil) {
		return nil, err
	}
	if err = l.Signals.PublishTable(
		ctx,
		signals.TableConfig[enumeration.Key, *enumeration.Enumeration]{
			SetName:    "sy_enumeration_set",
			DeleteName: "sy_enumeration_delete",
			Changes:    l.Enumeration.Changes,
			Resource:   enumeration.ResourceID,
		},
	); !ok(err, nil) {
		return nil, err
	}
	if err = l.Signals.PublishActions(
		ctx,
		signals.ActionConfig[enumeration.Key, enumeration.Action]{
			Name:     "sy_enumeration_action_set",
			Actions:  l.Enumeration.Actions(),
			Resource: enumeration.ResourceID,
		},
	); !ok(err, nil) {
		return nil, err
	}
	if err = l.Signals.PublishTable(
		ctx,
		signals.TableConfig[scale.Key, *scale.Scale]{
			SetName:    "sy_scale_set",
			DeleteName: "sy_scale_delete",
			Changes:    l.Scale.Changes,
			Resource:   scale.ResourceID,
		},
	); !ok(err, nil) {
		return nil, err
	}
	if err = l.Signals.PublishActions(
		ctx,
		signals.ActionConfig[scale.Key, scale.Action]{
			Name:     "sy_scale_action_set",
			Actions:  l.Scale.Actions(),
			Resource: scale.ResourceID,
		},
	); !ok(err, nil) {
		return nil, err
	}
	if err = l.Signals.PublishTable(
		ctx,
		signals.TableConfig[text.Key, *text.Style]{
			SetName:    "sy_text_style_set",
			DeleteName: "sy_text_style_delete",
			Changes:    l.Text.Changes,
			Resource:   text.ResourceID,
		},
	); !ok(err, nil) {
		return nil, err
	}
	if err = l.Signals.PublishActions(
		ctx,
		signals.ActionConfig[text.Key, text.Action]{
			Name:     "sy_text_style_action_set",
			Actions:  l.Text.Actions(),
			Resource: text.ResourceID,
		},
	); !ok(err, nil) {
		return nil, err
	}
	if err = l.Signals.PublishTable(
		ctx,
		signals.TableConfig[status.Key, *status.Status[any]]{
			Changes:  l.Status.Changes,
			Resource: status.ResourceID,
		},
	); !ok(err, nil) {
		return nil, err
	}
	// The Driver reads sy_status_set as statuses, so actions take their own channel.
	if err = l.Signals.PublishActions(
		ctx,
		signals.ActionConfig[status.Key, status.Action]{
			Name:     "sy_status_action_set",
			Actions:  l.Status.Actions(),
			Resource: status.ResourceID,
		},
	); !ok(err, nil) {
		return nil, err
	}
	if l.Control, err = control.OpenService(ctx, control.ServiceConfig{
		Instrumentation: cfg.Child("control"),
		Framer:          l.Framer,
		Signals:         l.Signals,
	}); !ok(err, l.Control) {
		return nil, err
	}
	if err = passwordversions.MoveLegacy(
		ctx,
		cfg.Distribution.DB,
		cfg.Child("password"),
	); !ok(err, nil) {
		return nil, err
	}
	// Users and racks reference roles, and racks take the Driver role, so roles open
	// first.
	roles, err := rbac.OpenRoles(ctx, rbac.RolesConfig{
		Instrumentation: cfg.Child("rbac"),
		DB:              cfg.Distribution.DB,
		Signals:         l.Signals,
	})
	if !ok(err, roles) {
		return nil, err
	}
	if err = l.Signals.PublishActions(
		ctx,
		signals.ActionConfig[role.Key, role.Action]{
			Name:     "sy_role_action_set",
			Actions:  roles.Role.Actions(),
			Resource: role.ResourceID,
		},
	); !ok(err, nil) {
		return nil, err
	}
	if err = l.Signals.PublishActions(
		ctx,
		signals.ActionConfig[policy.Key, policy.Action]{
			Name:     "sy_policy_action_set",
			Actions:  roles.Policy.Actions(),
			Resource: policy.ResourceID,
		},
	); !ok(err, nil) {
		return nil, err
	}
	passwordCipher, err := secret.OpenCipher(
		ctx,
		cfg.Distribution.DB,
		cfg.SecretsKey,
		passwordDataKeyKey,
	)
	if !ok(err, nil) {
		return nil, err
	}
	if l.Password, err = password.OpenService(ctx, password.ServiceConfig{
		Instrumentation: cfg.Child("password"),
		DB:              cfg.Distribution.DB,
		Cipher:          passwordCipher,
		FIPS:            cfg.FIPS,
		WeakHashes:      cfg.WeakPasswordHashes,
	}); !ok(err, l.Password) {
		return nil, err
	}
	if l.User, err = user.OpenService(ctx, user.ServiceConfig{
		Instrumentation: cfg.Child("user"),
		DB:              cfg.Distribution.DB,
		Signals:         l.Signals,
	}); !ok(err, l.User) {
		return nil, err
	}
	// A write to a password checks its reference to the user table, so the clear runs
	// after the user table opens. The root user is provisioned after the clear, so it
	// logs in with its password from the start settings or a generated one.
	if resetPending {
		if err = cfg.Distribution.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return l.Password.NewWriter(tx).ClearHashes(ctx)
		}); !ok(err, nil) {
			return nil, err
		}
	}
	if err = l.Signals.PublishActions(
		ctx,
		signals.ActionConfig[user.Key, user.Action]{
			Name:     "sy_user_action_set",
			Actions:  l.User.Actions(),
			Resource: user.ResourceID,
		},
	); !ok(err, nil) {
		return nil, err
	}
	if l.Core, err = core.OpenService(ctx, core.ServiceConfig{
		Instrumentation: cfg.Child("core"),
		DB:              cfg.Distribution.DB,
		Storage:         cfg.Storage,
		Key:             cfg.Distribution.Identity.Key,
	}); !ok(err, l.Core) {
		return nil, err
	}
	if l.Avatar, err = avatar.OpenService(ctx, avatar.ServiceConfig{
		Instrumentation: cfg.Child("avatar"),
		DB:              cfg.Distribution.DB,
		Signals:         l.Signals,
	}); !ok(err, l.Avatar) {
		return nil, err
	}
	if l.APIKey, err = apikey.OpenService(ctx, apikey.ServiceConfig{
		Instrumentation: cfg.Child("apikey"),
		DB:              cfg.Distribution.DB,
		MaxLifetime:     telem.TimeSpan(cfg.APIKeyMaxLifetime),
	}); !ok(err, l.APIKey) {
		return nil, err
	}
	if l.Rack, err = rack.OpenService(ctx, rack.ServiceConfig{
		Instrumentation:        cfg.Child("rack"),
		DB:                     cfg.Distribution.DB,
		HostKey:                cfg.Distribution.Identity.HostKey,
		Status:                 l.Status,
		DriverRole:             roles.Builtin.DriverKey,
		EmbeddedDriverDisabled: cfg.EmbeddedDriverDisabled,
	}); !ok(err, l.Rack) {
		return nil, err
	}
	l.RackUpdate = update.New(version.Driver(), telem.Now)
	if err = l.Signals.PublishTable(
		ctx,
		signals.TableConfig[rack.Key, *rack.Rack]{
			Changes:  l.Rack.Changes,
			Resource: rack.Key.ResourceID,
		},
	); !ok(err, nil) {
		return nil, err
	}
	coreRack, err := l.Rack.RetrieveOrCreateEmbedded(
		ctx,
		fmt.Sprintf("Node %d", cfg.Distribution.Identity.HostKey),
	)
	if !ok(err, nil) {
		return nil, err
	}
	// The Driver reads sy_rack_set as racks, so actions take their own channel.
	if err = l.Signals.PublishActions(
		ctx,
		signals.ActionConfig[rack.Key, rack.Action]{
			Name:     "sy_rack_action_set",
			Actions:  l.Rack.Actions(),
			Resource: rack.Key.ResourceID,
		},
	); !ok(err, nil) {
		return nil, err
	}
	if l.RBAC, err = rbac.NewService(ctx, rbac.ServiceConfig{
		Instrumentation: cfg.Child("rbac"),
		DB:              cfg.Distribution.DB,
		Roles:           roles,
		User:            l.User,
		Rack:            l.Rack,
		Shipped:         text.BuiltinIDs(),
	}); !ok(err, nil) {
		return nil, err
	}
	// The RBAC migrations give each stored user a role, so the root user is provisioned
	// after them.
	root, rootPasswordChanged, err := l.provisionRoot(ctx, cfg, roles.Builtin.OwnerKey)
	if !ok(err, nil) {
		return nil, err
	}
	if l.Invite, err = invite.OpenService(ctx, invite.ServiceConfig{
		Instrumentation: cfg.Child("invite"),
		DB:              cfg.Distribution.DB,
	}); !ok(err, l.Invite) {
		return nil, err
	}
	if l.OIDC, err = oidc.OpenService(ctx, oidc.ServiceConfig{
		Instrumentation: cfg.Child("oidc"),
		DB:              cfg.Distribution.DB,
		User:            l.User,
		NewUserRole:     roles.Builtin.ViewerKey,
		Providers:       cfg.OIDCProviders,
		CopyPicture:     l.Avatar.CopyPicture,
	}); !ok(err, l.OIDC) {
		return nil, err
	}
	accepts := func(m auth.Method) bool {
		return len(cfg.AuthMethods) == 0 || slices.Contains(cfg.AuthMethods, m)
	}
	var authenticators auth.Authenticators
	if accepts(auth.MethodPassword) {
		authenticators.Password = l.Password
	}
	if accepts(auth.MethodAPIKey) {
		authenticators.APIKey = l.APIKey
	}
	if len(cfg.OIDCProviders) > 0 && accepts(auth.MethodOIDC) {
		authenticators.OIDC = l.OIDC
	}
	if len(authenticators.Methods()) == 0 {
		return nil, errors.Wrap(
			validate.ErrValidation,
			"no login method is accepted: oidc needs at least one provider",
		)
	}
	if authenticators.Password == nil && authenticators.OIDC == nil {
		cfg.L.Warn("no person can log in except with an API key, because password " +
			"login is off and no OpenID Connect provider is accepted. To get back " +
			"in, add password to auth-methods and restart the Core")
	}
	if l.Auth, err = auth.OpenService(ctx, auth.ServiceConfig{
		Instrumentation: cfg.Child("auth"),
		DB:              cfg.Distribution.DB,
		Authenticators:  authenticators,
		Disabled:        l.User.Disabled,
		IdleTimeout:     cfg.SessionIdleTimeout,
	}); !ok(err, l.Auth) {
		return nil, err
	}
	setupCfg := setup.ServiceConfig{
		Instrumentation: cfg.Child("setup"),
		Password:        l.Password,
	}
	// A person sets the password through a login with the old one, and a password in
	// the start settings replaces theirs at the next start.
	if authenticators.Password != nil && cfg.RootCredentials.Password == "" &&
		cfg.RootPasswordFile != "" {
		setupCfg.Username = cfg.RootCredentials.Username
		setupCfg.PasswordFile = cfg.RootPasswordFile
	}
	if l.Setup, err = setup.NewService(setupCfg); !ok(err, nil) {
		return nil, err
	}
	if rootPasswordChanged {
		if err = revokePasswordSessions(
			ctx,
			cfg.Distribution.DB,
			l.Password,
			l.Auth,
			root.ResourceID(),
		); !ok(err, nil) {
			return nil, err
		}
	}
	if l.Ranger, err = ranger.OpenService(ctx, ranger.ServiceConfig{
		Instrumentation: cfg.Child("ranger"),
		DB:              cfg.Distribution.DB,
		Group:           l.Group,
		Signals:         l.Signals,
	}); !ok(err, l.Ranger) {
		return nil, err
	}
	if l.RangeMetadata, err = metadata.OpenService(ctx, metadata.ServiceConfig{
		Instrumentation: cfg.Child("range_metadata"),
		DB:              cfg.Distribution.DB,
		Signals:         l.Signals,
	}); !ok(err, l.RangeMetadata) {
		return nil, err
	}
	// The visualization migrations read the projects converted from workspaces, so the
	// project table opens first.
	if l.Project, err = project.OpenService(ctx, project.ServiceConfig{
		Instrumentation: cfg.Child("project"),
		DB:              cfg.Distribution.DB,
	}); !ok(err, l.Project) {
		return nil, err
	}
	if err = l.Signals.PublishTable(
		ctx,
		signals.TableConfig[project.Key, *project.Project]{
			Changes:  l.Project.Changes,
			Resource: project.ResourceID,
		},
	); !ok(err, nil) {
		return nil, err
	}
	if err = l.Signals.PublishActions(
		ctx,
		signals.ActionConfig[project.Key, project.Action]{
			Name:     "sy_project_action_set",
			Actions:  l.Project.Actions(),
			Resource: project.ResourceID,
		},
	); !ok(err, nil) {
		return nil, err
	}
	if l.Commit, err = commit.OpenService(ctx, commit.ServiceConfig{
		Instrumentation: cfg.Child("commit"),
		DB:              cfg.Distribution.DB,
	}); !ok(err, l.Commit) {
		return nil, err
	}
	if l.Git, err = git.OpenService(ctx, git.ServiceConfig{
		Instrumentation: cfg.Child("git"),
		DB:              cfg.Distribution.DB,
	}); !ok(err, l.Git) {
		return nil, err
	}
	if l.Retention, err = retention.OpenService(ctx, retention.ServiceConfig{
		Instrumentation: cfg.Child("retention"),
		DB:              cfg.Distribution.DB,
		Signals:         l.Signals,
	}); !ok(err, l.Retention) {
		return nil, err
	}
	if l.Replication, err = replication.OpenService(ctx, replication.ServiceConfig{
		Instrumentation: cfg.Child("replication"),
		DB:              cfg.Distribution.DB,
		Channel:         l.Channel,
		ClusterKey:      cfg.Distribution.Identity.Key,
		// Metrics opens later, and before the first save of a rule.
		MetricsFolder: func() group.Key { return l.Metrics.Folder() },
		IsMetric:      func(ch channel.Channel) bool { return l.Metrics.IsMetric(ch) },
	}); !ok(err, l.Replication) {
		return nil, err
	}
	if err = l.Signals.PublishTable(
		ctx,
		signals.TableConfig[replication.Key, *replication.Rule]{
			Changes:  l.Replication.Changes,
			Resource: replication.ResourceID,
		},
	); !ok(err, nil) {
		return nil, err
	}
	if err = l.Signals.PublishTable(
		ctx,
		signals.TableConfig[link.Key, *replication.Destination]{
			Changes:  l.Replication.DestinationChanges,
			Resource: replication.DestinationID,
			SetKey:   signals.UnmarshalEntryKey[link.Key, *replication.Destination],
		},
	); !ok(err, nil) {
		return nil, err
	}
	if err = l.Signals.PublishActions(
		ctx,
		signals.ActionConfig[replication.Key, replication.Action]{
			Name:     "sy_replication_rule_action_set",
			Actions:  l.Replication.Actions(),
			Resource: replication.ResourceID,
		},
	); !ok(err, nil) {
		return nil, err
	}
	imports := indexImport{
		ins:          cfg.Child("import"),
		framer:       cfg.Distribution.Framer,
		channels:     l.Channel,
		calculations: l.Calculation,
		statuses:     l.Status,
	}
	l.ImEx = imex.NewService(imex.ServiceConfig{
		Moves: imports.moves,
		PlanMove: func(
			ctx context.Context,
			snap gorp.Snapshot,
			env imex.Envelope,
			opts imex.ImportOptions,
			target gorp.Target,
		) (string, bool, error) {
			return programImport{
				indexImport: imports, arcs: l.Arc,
			}.planMove(ctx, snap, env, opts, target)
		},
	})
	if l.Schematic, err = schematic.OpenService(ctx, schematic.ServiceConfig{
		Instrumentation: cfg.Child("schematic"),
		DB:              cfg.Distribution.DB,
		Group:           l.Group,
		Signals:         l.Signals,
		ImEx:            l.ImEx,
		Enumeration:     l.Enumeration,
		Units:           l.Channel.UnitTexts,
	}); !ok(err, l.Schematic) {
		return nil, err
	}
	if l.LinePlot, err = lineplot.OpenService(ctx, lineplot.ServiceConfig{
		Instrumentation: cfg.Child("lineplot"),
		DB:              cfg.Distribution.DB,
		Signals:         l.Signals,
		ImEx:            l.ImEx,
		Color:           l.Color,
		Ranger:          l.Ranger,
		Channel:         l.Channel,
	}); !ok(err, l.LinePlot) {
		return nil, err
	}
	missed := linePlots.set(l.LinePlot)
	// The hook records a missed key inside a transaction, which holds the DB alone
	// until it ends. This transaction waits for it, so it reads the data type that it
	// commits.
	if err = cfg.Distribution.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return l.LinePlot.NewWriter(tx).SyncAllKinds(ctx, missed...)
	}); err != nil {
		return nil, err
	}
	if l.ICD, err = icd.OpenService(ctx, icd.ServiceConfig{
		Instrumentation: cfg.Child("icd"),
		DB:              cfg.Distribution.DB,
		Signals:         l.Signals,
		ImEx:            l.ImEx,
		Enumeration:     l.Enumeration,
		Scale:           l.Scale,
	}); !ok(err, l.ICD) {
		return nil, err
	}
	if l.Log, err = log.OpenService(ctx, log.ServiceConfig{
		Instrumentation: cfg.Child("log"),
		DB:              cfg.Distribution.DB,
		Signals:         l.Signals,
		ImEx:            l.ImEx,
	}); !ok(err, l.Log) {
		return nil, err
	}
	if l.Video, err = video.OpenService(ctx, video.ServiceConfig{
		Instrumentation: cfg.Child("video"),
		DB:              cfg.Distribution.DB,
		ImEx:            l.ImEx,
	}); !ok(err, l.Video) {
		return nil, err
	}
	if err = l.Signals.PublishActions(
		ctx,
		signals.ActionConfig[video.Key, video.Action]{
			Name:     "sy_video_set",
			Actions:  l.Video.Actions(),
			Resource: video.ResourceID,
			Table:    "video",
		},
	); !ok(
		err,
		nil,
	) {
		return nil, err
	}
	if err = l.Signals.PublishTable(ctx, signals.TableConfig[video.Key, *video.Video]{
		Changes:     l.Video.Changes,
		Resource:    video.ResourceID,
		SetDisabled: new(true),
	}); !ok(err, nil) {
		return nil, err
	}
	if l.Panel, err = panel.OpenService(ctx, panel.ServiceConfig{
		Instrumentation: cfg.Child("panel"),
		DB:              cfg.Distribution.DB,
		Signals:         l.Signals,
	}); !ok(err, l.Panel) {
		return nil, err
	}
	if l.Table, err = table.OpenService(ctx, table.ServiceConfig{
		Instrumentation: cfg.Child("table"),
		DB:              cfg.Distribution.DB,
		Signals:         l.Signals,
		ImEx:            l.ImEx,
		Units:           l.Channel.UnitTexts,
	}); !ok(err, l.Table) {
		return nil, err
	}
	if l.Grant, err = grant.OpenService(ctx, grant.ServiceConfig{
		Instrumentation: cfg.Child("grant"),
		DB:              cfg.Distribution.DB,
	}); !ok(err, l.Grant) {
		return nil, err
	}
	if l.Secret, err = secret.OpenService(ctx, secret.ServiceConfig{
		Instrumentation: cfg.Child("secret"),
		DB:              cfg.Distribution.DB,
		Signals:         l.Signals,
		Grant:           l.Grant,
		EncryptionKey:   cfg.SecretsKey,
		Rack:            coreRack.Key,
		Folder:          secretsFolder,
	}); !ok(err, l.Secret) {
		return nil, err
	}
	if resetPending {
		if err = cfg.Distribution.DB.WithTx(ctx, func(tx gorp.Tx) error {
			if err := l.Secret.NewWriter(tx).ClearValues(ctx); err != nil {
				return err
			}
			return secret.FinishReset(ctx, tx)
		}); !ok(err, nil) {
			return nil, err
		}
	}
	if l.Certificate, err = certificate.OpenService(ctx, certificate.ServiceConfig{
		Instrumentation: cfg.Child("certificate"),
		DB:              cfg.Distribution.DB,
		Secret:          l.Secret,
		Status:          l.Status,
		Signals:         l.Signals,
		Rack:            coreRack.Key,
		HostKey:         cfg.Distribution.Identity.HostKey,
		CA:              cfg.CA,
		Listeners:       cfg.Listeners,
	}); !ok(err, l.Certificate) {
		return nil, err
	}
	if l.GitRemote, err = remote.OpenService(ctx, remote.ServiceConfig{
		Instrumentation: cfg.Child("git.remote"),
		DB:              cfg.Distribution.DB,
		Git:             l.Git,
		Status:          l.Status,
		Secret:          l.Secret,
		Certificate:     l.Certificate,
		Rack:            coreRack.Key,
		Signals:         l.Signals,
	}); !ok(err, l.GitRemote) {
		return nil, err
	}
	if l.RangeConfiguration, err = configuration.NewService(configuration.ServiceConfig{
		DB:      cfg.Distribution.DB,
		Ranger:  l.Ranger,
		Project: l.Project,
		Commit:  l.Commit,
		Git:     l.Git,
		Remote:  l.GitRemote,
	}); !ok(err, nil) {
		return nil, err
	}
	if l.GitUnit, err = unit.OpenService(unit.ServiceConfig{
		Instrumentation: cfg.Child("git.unit"),
		DB:              cfg.Distribution.DB,
		Git:             l.Git,
		Remote:          l.GitRemote,
		Commit:          l.Commit,
		Project:         l.Project,
		User:            l.User,
	}); !ok(err, l.GitUnit) {
		return nil, err
	}
	if closer, err := l.Signals.PublishJSON(
		ctx,
		signals.JSONPublisherConfig[string]{
			Observable: l.GitUnit.Observe(),
			SetName:    unit.SetChannelName,
		},
	); !ok(err, closer) {
		return nil, err
	}
	if l.Device, err = device.OpenService(ctx, device.ServiceConfig{
		Instrumentation: cfg.Child("device"),
		DB:              cfg.Distribution.DB,
		Status:          l.Status,
	}); !ok(err, l.Device) {
		return nil, err
	}
	if l.NI, err = ni.OpenService(ctx, ni.ServiceConfig{
		Instrumentation: cfg.Child("ni"),
		DB:              cfg.Distribution.DB,
		Status:          l.Status,
		Signals:         l.Signals,
		Legacy:          l.Device,
		Channel:         l.Channel,
		Scale:           l.Scale,
	}); !ok(err, l.NI) {
		return nil, err
	}
	if l.OPCUA, err = opcua.OpenService(ctx, opcua.ServiceConfig{
		Instrumentation: cfg.Child("opcua"),
		DB:              cfg.Distribution.DB,
		Status:          l.Status,
		Secret:          l.Secret,
		Certificate:     l.Certificate,
		Signals:         l.Signals,
		Legacy:          l.Device,
		Channel:         l.Channel,
		Scale:           l.Scale,
	}); !ok(err, l.OPCUA) {
		return nil, err
	}
	if l.LabJack, err = labjack.OpenService(ctx, labjack.ServiceConfig{
		Instrumentation: cfg.Child("labjack"),
		DB:              cfg.Distribution.DB,
		Status:          l.Status,
		Signals:         l.Signals,
		Legacy:          l.Device,
		Channel:         l.Channel,
		Scale:           l.Scale,
	}); !ok(err, l.LabJack) {
		return nil, err
	}
	if l.Logix, err = logix.OpenService(ctx, logix.ServiceConfig{
		Instrumentation: cfg.Child("logix"),
		DB:              cfg.Distribution.DB,
		Status:          l.Status,
		Rack:            l.Rack,
		Signals:         l.Signals,
		Channel:         l.Channel,
		Scale:           l.Scale,
	}); !ok(err, l.Logix) {
		return nil, err
	}
	if l.Modbus, err = modbus.OpenService(ctx, modbus.ServiceConfig{
		Instrumentation: cfg.Child("modbus"),
		DB:              cfg.Distribution.DB,
		Status:          l.Status,
		Signals:         l.Signals,
		Legacy:          l.Device,
		Channel:         l.Channel,
		Scale:           l.Scale,
	}); !ok(err, l.Modbus) {
		return nil, err
	}
	if l.EtherCAT, err = ethercat.OpenService(ctx, ethercat.ServiceConfig{
		Instrumentation: cfg.Child("ethercat"),
		DB:              cfg.Distribution.DB,
		Status:          l.Status,
		Signals:         l.Signals,
		Legacy:          l.Device,
		Channel:         l.Channel,
		Scale:           l.Scale,
	}); !ok(err, l.EtherCAT) {
		return nil, err
	}
	if l.HTTP, err = http.OpenService(ctx, http.ServiceConfig{
		Instrumentation: cfg.Child("http"),
		DB:              cfg.Distribution.DB,
		Channel:         l.Channel,
		ICD:             l.ICD,
		Enumeration:     l.Enumeration,
		Status:          l.Status,
		Secret:          l.Secret,
		Certificate:     l.Certificate,
		Signals:         l.Signals,
	}); !ok(err, l.HTTP) {
		return nil, err
	}
	if l.Kafka, err = kafka.OpenService(ctx, kafka.ServiceConfig{
		Instrumentation: cfg.Child("kafka"),
		DB:              cfg.Distribution.DB,
		Channel:         l.Channel,
		ICD:             l.ICD,
		Enumeration:     l.Enumeration,
		Status:          l.Status,
		Secret:          l.Secret,
		Certificate:     l.Certificate,
		Rack:            l.Rack,
		Signals:         l.Signals,
	}); !ok(err, l.Kafka) {
		return nil, err
	}
	if l.Serial, err = serial.OpenService(ctx, serial.ServiceConfig{
		Instrumentation: cfg.Child("serial"),
		DB:              cfg.Distribution.DB,
		Channel:         l.Channel,
		ICD:             l.ICD,
		Status:          l.Status,
		Signals:         l.Signals,
	}); !ok(err, l.Serial) {
		return nil, err
	}
	if l.TCP, err = tcp.OpenService(ctx, tcp.ServiceConfig{
		Instrumentation: cfg.Child("tcp"),
		DB:              cfg.Distribution.DB,
		Channel:         l.Channel,
		ICD:             l.ICD,
		Status:          l.Status,
		Signals:         l.Signals,
	}); !ok(err, l.TCP) {
		return nil, err
	}
	if l.UDP, err = udp.OpenService(ctx, udp.ServiceConfig{
		Instrumentation: cfg.Child("udp"),
		DB:              cfg.Distribution.DB,
		Channel:         l.Channel,
		ICD:             l.ICD,
		Status:          l.Status,
		Signals:         l.Signals,
	}); !ok(err, l.UDP) {
		return nil, err
	}
	if l.CAN, err = can.OpenService(ctx, can.ServiceConfig{
		Instrumentation: cfg.Child("can"),
		DB:              cfg.Distribution.DB,
		Channel:         l.Channel,
		ICD:             l.ICD,
		Legacy:          l.Device,
		Status:          l.Status,
		Signals:         l.Signals,
	}); !ok(err, l.CAN) {
		return nil, err
	}
	if l.WebSocket, err = websocket.OpenService(ctx, websocket.ServiceConfig{
		Instrumentation: cfg.Child("websocket"),
		DB:              cfg.Distribution.DB,
		Channel:         l.Channel,
		ICD:             l.ICD,
		Status:          l.Status,
		Secret:          l.Secret,
		Certificate:     l.Certificate,
		Signals:         l.Signals,
	}); !ok(err, l.WebSocket) {
		return nil, err
	}
	// Arc task configs reference Arcs, and the task migrations write them.
	arcTable, err := arc.OpenTable(ctx, arc.TableConfig{
		Instrumentation: cfg.Child("arc"),
		DB:              cfg.Distribution.DB,
		Status:          l.Status,
	})
	if !ok(err, arcTable) {
		return nil, err
	}
	if l.ArcTask, err = arctask.OpenService(ctx, arctask.ServiceConfig{
		Instrumentation: cfg.Child("arc_task"),
		DB:              cfg.Distribution.DB,
	}); !ok(err, l.ArcTask) {
		return nil, err
	}
	if l.RackTask, err = racktask.OpenService(ctx, racktask.ServiceConfig{
		Instrumentation: cfg.Child("rack_task"),
		DB:              cfg.Distribution.DB,
	}); !ok(err, l.RackTask) {
		return nil, err
	}
	if l.PagerDuty, err = pdruntime.OpenService(ctx, pdruntime.ServiceConfig{
		Instrumentation: cfg.Child("pagerduty"),
		DB:              cfg.Distribution.DB,
		Secret:          l.Secret,
		Rack:            coreRack.Key,
	}); !ok(err, l.PagerDuty) {
		return nil, err
	}
	if l.MQTT, err = mqtt.OpenService(ctx, mqtt.ServiceConfig{
		Instrumentation: cfg.Child("mqtt"),
		DB:              cfg.Distribution.DB,
		Channel:         l.Channel,
		ICD:             l.ICD,
		Enumeration:     l.Enumeration,
		Status:          l.Status,
		Secret:          l.Secret,
		Certificate:     l.Certificate,
		Rack:            l.Rack,
		Signals:         l.Signals,
	}); !ok(err, l.MQTT) {
		return nil, err
	}
	if l.RTSP, err = rtsp.OpenService(ctx, rtsp.ServiceConfig{
		Instrumentation: cfg.Child("rtsp"),
		DB:              cfg.Distribution.DB,
		Channel:         l.Channel,
		Status:          l.Status,
		Secret:          l.Secret,
		Certificate:     l.Certificate,
		Rack:            l.Rack,
		Signals:         l.Signals,
	}); !ok(err, l.RTSP) {
		return nil, err
	}
	if l.Link, err = link.OpenService(ctx, link.ServiceConfig{
		Instrumentation: cfg.Child("link"),
		DB:              cfg.Distribution.DB,
		Core:            l.Core,
		Status:          l.Status,
		Secret:          l.Secret,
		Certificate:     l.Certificate,
		Access:          l.RBAC,
		User:            l.User,
		Rack:            coreRack.Key,
		Signals:         l.Signals,
		PlaintextServed: new(cfg.CA == nil),
	}); !ok(err, l.Link) {
		return nil, err
	}
	if l.Sift, err = sift.OpenService(ctx, sift.ServiceConfig{
		Instrumentation: cfg.Child("sift"),
		DB:              cfg.Distribution.DB,
		Status:          l.Status,
		Secret:          l.Secret,
		Certificate:     l.Certificate,
		Rack:            l.Rack,
		Signals:         l.Signals,
	}); !ok(err, l.Sift) {
		return nil, err
	}
	ok(nil, xio.NoFailCloserFunc(l.Rack.CopyOutages(rackedDevices...)))
	if l.File, err = file.OpenService(ctx, file.ServiceConfig{
		Instrumentation: cfg.Child("file"),
		DB:              cfg.Distribution.DB,
	}); !ok(err, l.File) {
		return nil, err
	}
	if l.LinkBackup, err = linkbackup.OpenService(linkbackup.ServiceConfig{
		Instrumentation: cfg.Child("link_backup"),
		DB:              cfg.Distribution.DB,
		Storage:         cfg.Storage,
		Link:            l.Link,
		Core:            l.Core,
		Status:          l.Status,
	}); !ok(err, nil) {
		return nil, err
	}
	if l.ReplicationPolicy, err = replicationpolicy.OpenService(
		ctx,
		replicationpolicy.ServiceConfig{
			Instrumentation: cfg.Child("replication_policy"),
			DB:              cfg.Distribution.DB,
			ClusterKey:      cfg.Distribution.Identity.Key,
			Link:            l.Link,
			Status:          l.Status,
		},
	); !ok(err, l.ReplicationPolicy) {
		return nil, err
	}
	if err = l.Signals.PublishTable(
		ctx,
		signals.TableConfig[replicationpolicy.Key, *replicationpolicy.Policy]{
			Changes:  l.ReplicationPolicy.Changes,
			Resource: replicationpolicy.ResourceID,
		},
	); !ok(err, nil) {
		return nil, err
	}
	if err = l.Signals.PublishActions(
		ctx,
		signals.ActionConfig[replicationpolicy.Key, replicationpolicy.Action]{
			Name:     "sy_replication_policy_action_set",
			Actions:  l.ReplicationPolicy.Actions(),
			Resource: replicationpolicy.ResourceID,
		},
	); !ok(err, nil) {
		return nil, err
	}
	configStores := slices.Concat(
		l.NI.Stores(), l.OPCUA.Stores(), l.LabJack.Stores(), l.Modbus.Stores(),
		l.EtherCAT.Stores(), l.HTTP.Stores(), l.Kafka.Stores(), l.ArcTask.Stores(),
		l.RackTask.Stores(), l.PagerDuty.Stores(), l.MQTT.Stores(), l.Sift.Stores(),
		l.File.Stores(), l.Serial.Stores(), l.TCP.Stores(), l.UDP.Stores(),
		l.CAN.Stores(), l.WebSocket.Stores(), l.RTSP.Stores(), l.Logix.Stores(),
	)
	if taskConfigs, err = taskconfig.NewRegistry(configStores...); !ok(err, nil) {
		return nil, err
	}
	l.TaskPoints = taskConfigs.Points
	if l.Task, err = task.OpenService(ctx, task.ServiceConfig{
		Instrumentation: cfg.Child("task"),
		DB:              cfg.Distribution.DB,
		Channel:         l.Channel,
		Rack:            l.Rack,
		Status:          l.Status,
		Signals:         l.Signals,
		ImEx:            l.ImEx,
		Configs:         taskConfigs,
		MatchArcs:       l.ArcTask.MatchArcs,
		ICDUses:         l.ICD.Uses,
		Holders:         l.TaskHolders,
		RackOf: taskRackOf(
			coreRack.Key, (link.Link{}).CustomTypeName(),
		),
		// An Arc task holds a key and hash pointing at an Arc document, so it has no
		// file form of its own, and the Arc service owns the "arc" file type.
		ImExExcluded: []string{arctask.Type},
	}); !ok(err, l.Task) {
		return nil, err
	}
	if l.TaskStopper, err = task.NewStopper(task.StopperConfig{
		DB:     cfg.Distribution.DB,
		Task:   l.Task,
		Status: l.Status,
		Framer: l.Framer,
	}); !ok(err, nil) {
		return nil, err
	}
	if l.TaskProvision, err = provision.NewService(provision.ServiceConfig{
		Task:    l.Task,
		Channel: l.Channel,
		Configs: taskConfigs,
	}); !ok(err, nil) {
		return nil, err
	}
	if l.Activity, err = activity.NewService(activity.ServiceConfig{
		Instrumentation: cfg.Child("activity"),
		DB:              cfg.Distribution.DB,
		Task:            l.Task,
		Status:          l.Status,
	}); !ok(err, nil) {
		return nil, err
	}
	if l.Arc, err = arc.OpenService(
		ctx,
		arc.ServiceConfig{
			Instrumentation: cfg.Child("arc"),
			DB:              cfg.Distribution.DB,
			Table:           arcTable,
			Channel:         l.Channel,
			Group:           l.Group,
			Task:            l.Task,
			MatchTasks:      l.ArcTask.MatchArcs,
			Status:          l.Status,
			Calculation:     l.Calculation,
			Signals:         l.Signals,
			ImEx:            l.ImEx,
			ImportRetired: func(
				ctx context.Context,
				tx gorp.Tx,
				a arc.Arc,
				opts imex.ImportOptions,
			) (arc.RetiredIndexes, error) {
				return programImport{
					indexImport: imports, arcs: l.Arc,
				}.retired(ctx, tx, a, opts)
			},
		},
	); !ok(err, l.Arc) {
		return nil, err
	}
	if l.View, err = view.OpenService(
		ctx,
		view.ServiceConfig{
			Instrumentation: cfg.Child("view"),
			DB:              cfg.Distribution.DB,
			Signals:         l.Signals,
		},
	); !ok(err, l.View) {
		return nil, err
	}
	if l.Resource, err = resource.NewService(resource.ServiceConfig{
		Providers: map[resource.Type]resource.Provider{
			resource.TypeArc:                    l.Arc.Resources(),
			resource.TypeArcFolder:              l.Arc.FolderResources(),
			resource.TypeCalculation:            l.Calculation.Resources(),
			resource.TypeCANBus:                 l.CAN.Buses.Resources(),
			resource.TypeCertificate:            l.Certificate.Resources(),
			resource.TypeChannel:                l.Channel.Resources(),
			resource.TypeRetentionRule:          l.Retention.Resources(),
			resource.TypeReplicationRule:        l.Replication.Resources(),
			resource.TypeReplicationDestination: l.Replication.DestinationResources(),
			resource.TypeReplicationPolicy:      l.ReplicationPolicy.Resources(),
			resource.TypeColor:                  l.Color.Resources(),
			resource.TypeCommit:                 l.Commit.Resources(),
			resource.TypeCoreLink:               l.Link.Resources(),
			resource.TypeEnumeration:            l.Enumeration.Resources(),
			resource.TypeEtherCATMaster:         l.EtherCAT.Masters.Resources(),
			resource.TypeEtherCATSlave:          l.EtherCAT.Slaves.Resources(),
			resource.TypeGitRemote:              l.GitRemote.Resources(),
			resource.TypeGroup:                  l.Group.Resources(),
			resource.TypeHTTPServer:             l.HTTP.Servers.Resources(),
			resource.TypeICD:                    l.ICD.Resources(),
			resource.TypeKafkaCluster:           l.Kafka.Clusters.Resources(),
			resource.TypeLabel:                  l.Label.Resources(),
			resource.TypeLabjackDevice:          l.LabJack.Devices.Resources(),
			resource.TypeLineplot:               l.LinePlot.Resources(),
			resource.TypeLog:                    l.Log.Resources(),
			resource.TypeLogixController:        l.Logix.Controllers.Resources(),
			resource.TypeMqttBroker:             l.MQTT.Brokers.Resources(),
			resource.TypeRTSPCamera:             l.RTSP.Cameras.Resources(),
			resource.TypeModbusServer:           l.Modbus.Servers.Resources(),
			resource.TypeNIChassis:              l.NI.Chassis.Resources(),
			resource.TypeNIDevice:               l.NI.Devices.Resources(),
			resource.TypeNode:                   l.Node.Resources(),
			resource.TypeOPCUAServer:            l.OPCUA.Servers.Resources(),
			resource.TypePanel:                  l.Panel.Resources(),
			resource.TypePolicy:                 l.RBAC.Policy.Resources(),
			resource.TypeProject:                l.Project.Resources(),
			resource.TypeRack:                   l.Rack.Resources(),
			resource.TypeRange:                  l.Ranger.Resources(),
			resource.TypeRole:                   l.RBAC.Role.Resources(),
			resource.TypeScale:                  l.Scale.Resources(),
			resource.TypeSchematic:              l.Schematic.Resources(),
			resource.TypeSchematicSymbol:        l.Schematic.Symbol.Resources(),
			resource.TypeSecret:                 l.Secret.Resources(),
			resource.TypeSerialPort:             l.Serial.Ports.Resources(),
			resource.TypeSiftEnvironment:        l.Sift.Environments.Resources(),
			resource.TypeStatus:                 l.Status.Resources(),
			resource.TypeTable:                  l.Table.Resources(),
			resource.TypeTCPServer:              l.TCP.Servers.Resources(),
			resource.TypeTextStyle:              l.Text.Resources(),
			resource.TypeTask:                   l.Task.Resources(),
			resource.TypeUDPSocket:              l.UDP.Sockets.Resources(),
			resource.TypeUser:                   l.User.Resources(),
			resource.TypeVideo:                  l.Video.Resources(),
			resource.TypeView:                   l.View.Resources(),
			resource.TypeWebsocketServer:        l.WebSocket.Servers.Resources(),
		},
		Denied: map[resource.Type]resource.Denial{
			resource.TypeCalculation: l.Calculation.Denial,
		},
	}); !ok(err, nil) {
		return nil, err
	}
	if l.TaskMove, err = move.NewService(move.ServiceConfig{
		DB:      cfg.Distribution.DB,
		Task:    l.Task,
		Configs: taskConfigs,
		Names:   l.Resource.Names,
		Named:   l.Resource.Named,
		Status:  l.Status,
	}); !ok(err, nil) {
		return nil, err
	}
	if l.Bundle, err = bundle.NewService(bundle.Config{
		Resource: l.Resource,
		Project:  l.Project,
		Group:    l.Group,
		Panel:    l.Panel,
		ImEx:     l.ImEx,
		Channel:  l.Channel,
		DB:       cfg.Distribution.DB,
	}); !ok(err, nil) {
		return nil, err
	}
	// Composition migrations move data across service boundaries, so they can only run
	// once every service table above is open: a table's own chain runs at open, before
	// later services have staged the legacy data these migrations consume. Table chains
	// handle single-table format upgrades; anything that reads another service's staged
	// data belongs here.
	timeUses := make(calculation.TimeUses)
	if err = gorp.Migrate(ctx, gorp.MigrateConfig{
		Instrumentation: cfg.Child("composition"),
		DB:              cfg.Distribution.DB,
		Namespace:       "Composition",
		Migrations: append(
			l.Panel.CompositionMigrations(),
			newCalculationGrantMigration(l.RBAC.Policy, l.Calculation),
			newGroupRemovalReport(l.Resource, l.Status),
			ontologyDropMigration,
			l.Group.BuiltinDeleteMigration(),
			l.Group.ProjectFolderDeleteMigration(),
			rangeAliasDropMigration,
			l.PagerDuty.SecretMigration(taskNames(l.Task)),
			l.Sift.DeviceMigration(l.Device),
			l.Sift.PositionMigration(),
			l.NI.AnalogScaleMigration(taskNames(l.Task)),
			l.NI.CounterScaleMigration(taskNames(l.Task)),
			l.NI.OutputScaleMigration(taskNames(l.Task)),
			l.LabJack.ScaleMigration(taskNames(l.Task)),
			l.EtherCAT.ScaleMigration(taskNames(l.Task)),
			l.Kafka.ICDMigration(taskNames(l.Task)),
			l.Kafka.WriteICDMigration(taskNames(l.Task)),
			l.Kafka.DeviceMigration(l.Device),
			l.OPCUA.TimeMigration(splitTask(l.Task, l.Status)),
			l.HTTP.ICDMigration(
				taskNames(l.Task), splitTask(l.Task, l.Status), l.Device,
			),
			l.HTTP.WriteICDMigration(taskNames(l.Task), l.Device),
			l.HTTP.DeviceMigration(l.Device),
			l.MQTT.ICDMigration(taskNames(l.Task), l.Device),
			l.MQTT.DeviceMigration(l.Device),
			l.Channel.UntypedDeleteMigration(),
			clearUnissuedChannelLinks(
				l.Schematic,
				l.Table,
				l.Arc,
				cfg.Distribution.Channel.IssuedAtFirstOpen,
			),
			structArcMigration,
			dashedArcMigration,
			moduleClashMigration,
			arcTextMigration,
			newRenameReport(l.Resource, l.Status),
			device.PolicyMigration(l.RBAC.Policy, l.Resource, movedDevices),
			l.Device.DropMigration(l.RBAC.Policy),
			newTimeNameMigration(l.Arc, timeUses),
			newPathMigration(l.Status),
			channelKeyMigration,
			l.Calculation.ClockMigration(calculation.ClockMigrationConfig{
				Status:       l.Status,
				Framer:       cfg.Distribution.Framer,
				ErrorHandler: cfg.ErrorHandler,
				Name:         holderName(l.Resource, l.TaskHolders),
				RecordOf:     l.TaskHolders.RecordOf,
				Uses:         timeUses,
				Views:        channelViews,
				Stream:       streamedChannels,
				Unlist:       unlistStreamed(l.Sift.Stream),
			}),
			indexRetirement{
				storage:      cfg.Storage.TS,
				framer:       cfg.Distribution.Framer,
				channels:     l.Channel,
				calculations: l.Calculation,
				arcs:         l.Arc,
				plots:        l.LinePlot,
				policies:     l.RBAC.Policy,
				statuses:     l.Status,
				name:         holderName(l.Resource, l.TaskHolders),
				stream:       streamedChannels,
				unlist:       unlistStreamed(l.Sift.Stream),
			}.migration(),
			newGraphMigration(l.Arc, l.Status),
			newUnitMigration(l.Channel, l.Schematic, l.Table),
			newDuplicateNameMigration(
				l.Status,
				l.Project,
				l.Group,
				l.Schematic,
				l.Schematic.Symbol,
				l.LinePlot,
				l.Log,
				l.Table,
				l.Video,
				l.Panel,
				l.Enumeration,
				l.ICD,
				l.Color,
				l.Arc,
				l.Task,
				l.Label,
				l.RBAC.Role,
				l.RBAC.Policy,
				l.Secret,
				l.Certificate,
				// A chassis keeps a name that a module of it has too.
				l.NI.Devices,
				l.NI.Chassis,
			),
			newHandleMigration(
				l.Project,
				l.Group,
				l.Schematic,
				l.Schematic.Symbol,
				l.LinePlot,
				l.Log,
				l.Table,
				l.Video,
				l.Panel,
				l.Scale,
				l.Enumeration,
				l.ICD,
				l.Color,
				l.Task,
				l.Label,
				l.RBAC.Role,
				l.RBAC.Policy,
				l.Secret,
				l.Certificate,
				// The handle of a module takes that of its chassis into account, and
				// the handle of a slave starts with that of its master.
				l.NI.Chassis,
				l.NI.Devices,
				l.EtherCAT.Masters,
				l.EtherCAT.Slaves,
				l.LabJack.Devices,
				l.OPCUA.Servers,
				l.Modbus.Servers,
				l.HTTP.Servers,
				l.MQTT.Brokers,
				l.Kafka.Clusters,
				l.Sift.Environments,
				l.CAN.Buses,
				l.Serial.Ports,
				l.TCP.Servers,
				l.UDP.Sockets,
				l.WebSocket.Servers,
				l.RTSP.Cameras,
				l.Logix.Controllers,
			),
			newArcListMigration(l.Arc),
		),
	}); !ok(err, nil) {
		return nil, err
	}
	// The times that the migration marks must be in their new channels before a writer
	// opens.
	if err = l.Channel.CopyExtraTimes(ctx); !ok(err, nil) {
		return nil, err
	}
	// The migrations can change configs and the records they reference, so the tasks
	// sync their configs after them and before the Driver configures the tasks.
	if err = l.Task.SyncConfigs(ctx); !ok(err, nil) {
		return nil, err
	}
	// Both changes are in one transaction, so a start that stops here does all of it
	// again, or finds it done.
	if err = cfg.Distribution.DB.WithTx(ctx, func(tx gorp.Tx) error {
		rebuilt, err := storage.TakeRebuilt(ctx, tx)
		if err != nil || !rebuilt {
			return err
		}
		return l.Task.DisableAutoStarts(ctx, tx)
	}); !ok(err, nil) {
		return nil, err
	}
	// The composition migrations rewrite stored Arc text, so the Arcs fill their
	// channel lists after them.
	if err = l.Arc.FillLists(ctx); !ok(err, nil) {
		return nil, err
	}
	if err = deleteRetiredChannels(
		ctx,
		cfg.Instrumentation,
		cfg.Distribution.DB,
		l.Channel,
	); !ok(err, nil) {
		return nil, err
	}
	if err = l.Signals.PublishReferenceChanges(
		ctx,
		types.Name[oidc.Link](),
	); !ok(err, nil) {
		return nil, err
	}
	arcFactory, err := arctask.NewFactory(arctask.FactoryConfig{
		Instrumentation: cfg.Child("arc.task"),
		DB:              cfg.Distribution.DB,
		Channel:         l.Channel,
		Framer:          l.Framer,
		Status:          l.Status,
		GetProgram:      l.Arc.DeployProgram,
		Ranger:          l.Ranger,
	})
	if !ok(err, nil) {
		return nil, err
	}
	pdSender, err := pdruntime.NewHTTPSender(
		pdruntime.EventsURL,
		&nethttp.Client{Timeout: 30 * time.Second},
	)
	if !ok(err, nil) {
		return nil, err
	}
	pdFactory, err := pdruntime.NewFactory(pdruntime.FactoryConfig{
		Instrumentation: cfg.Child("pagerduty"),
		DB:              cfg.Distribution.DB,
		Status:          l.Status,
		Secret:          l.Secret,
		Channel:         l.Channel,
		Sender:          pdSender,
	})
	if !ok(err, nil) {
		return nil, err
	}
	kafkaFactory, err := kafka.NewFactory(kafka.FactoryConfig{
		Instrumentation: cfg.Child("kafka"),
		DB:              cfg.Distribution.DB,
		Clusters:        l.Kafka.Clusters,
		Secret:          l.Secret,
		Certificate:     l.Certificate,
		Channel:         l.Channel,
		Framer:          l.Framer,
		Status:          l.Status,
		ICD:             l.ICD,
	})
	if !ok(err, nil) {
		return nil, err
	}
	rtspFactory, err := rtsp.NewFactory(rtsp.FactoryConfig{
		Instrumentation: cfg.Child("rtsp"),
		DB:              cfg.Distribution.DB,
		Cameras:         l.RTSP.Cameras,
		Secret:          l.Secret,
		Certificate:     l.Certificate,
		Channel:         l.Channel,
		Framer:          l.Framer,
		Status:          l.Status,
	})
	if !ok(err, nil) {
		return nil, err
	}
	if l.mqttFactory, err = mqtt.OpenFactory(mqtt.FactoryConfig{
		Instrumentation: cfg.Child("mqtt"),
		DB:              cfg.Distribution.DB,
		Brokers:         l.MQTT.Brokers,
		Secret:          l.Secret,
		Certificate:     l.Certificate,
		Channel:         l.Channel,
		Framer:          l.Framer,
		Status:          l.Status,
		ICD:             l.ICD,
	}); !ok(err, l.mqttFactory) {
		return nil, err
	}
	if l.siftFactory, err = sift.OpenFactory(ctx, sift.FactoryConfig{
		Instrumentation: cfg.Child("sift"),
		DB:              cfg.Distribution.DB,
		Status:          l.Status,
		Secret:          l.Secret,
		Environments:    l.Sift.Environments,
		Certificate:     l.Certificate,
		Ranger:          l.Ranger,
		Channel:         l.Channel,
		Framer:          l.Framer,
		Label:           l.Label,
		Task:            l.Task,
	}); !ok(err, l.siftFactory) {
		return nil, err
	}
	if l.ReplicationRuntime, err = replicationruntime.Open(
		ctx,
		replicationruntime.Config{
			Instrumentation: cfg.Child("replication_runtime"),
			Replication:     l.Replication,
			DB:              cfg.Distribution.DB,
			Status:          l.Status,
			Link:            l.Link,
			ClusterKey:      cfg.Distribution.Identity.Key,
			Project:         l.Project,
			Group:           l.Group,
			Channel:         l.Channel,
			Framer:          l.Framer,
			Range:           l.Ranger,
			Pair:            l.RangeMetadata,
			Label:           l.Label,
			Color:           l.Color,
		},
	); !ok(
		err,
		l.ReplicationRuntime,
	) {
		return nil, err
	}
	if l.RetentionRuntime, err = retentionruntime.NewService(
		retentionruntime.ServiceConfig{
			Instrumentation: cfg.Child("retention_runtime"),
			DB:              cfg.Distribution.DB,
			Retention:       l.Retention,
			Channel:         l.Channel,
			Ranger:          l.Ranger,
			Framer:          l.Framer,
			Status:          l.Status,
			DiskFull:        cfg.Storage.DiskFull,
			Needs: func(ctx context.Context) ([]retentionruntime.Need, error) {
				unsent, err := l.siftFactory.Unsent(ctx)
				if err != nil {
					return nil, err
				}
				needs := lo.Map(
					unsent,
					func(u sift.Unsent, _ int) retentionruntime.Need {
						return retentionruntime.Need{
							By: u.Task, Channel: u.Channel, TimeRange: u.TimeRange,
						}
					},
				)
				copying, err := l.ReplicationRuntime.Owed(ctx)
				if err != nil {
					return nil, err
				}
				for _, o := range copying {
					needs = append(needs, retentionruntime.Need{
						By:      "the copy to " + o.Link,
						Channel: o.Channel, TimeRange: o.TimeRange,
					})
				}
				return needs, nil
			},
		},
	); !ok(
		err,
		nil,
	) {
		return nil, err
	}
	fileFactory, err := file.NewFactory(file.FactoryConfig{
		Instrumentation: cfg.Child("file"),
		DB:              cfg.Distribution.DB,
		Status:          l.Status,
		SecretsDir:      cfg.SecretsDir,
	})
	if !ok(err, nil) {
		return nil, err
	}
	if l.Driver, err = driver.Open(ctx, driver.Config{
		Instrumentation: cfg.Child("driver"),
		DB:              cfg.Distribution.DB,
		Rack:            l.Rack,
		RackKey:         coreRack.Key,
		Task:            l.Task,
		Framer:          l.Framer,
		Channel:         l.Channel,
		Status:          l.Status,
		Factories: []driver.Factory{
			arcFactory,
			pdFactory,
			kafkaFactory,
			l.mqttFactory,
			l.siftFactory,
			fileFactory,
			rtspFactory,
		},
		HostKey: cfg.Distribution.Identity.HostKey,
	}); !ok(err, l.Driver) {
		return nil, err
	}
	// Composition migrations rewrite text with no stamp, so the tree opens after them.
	if l.Tree, err = tree.OpenService(ctx, tree.ServiceConfig{
		Channel:   l.Channel,
		Group:     l.Group,
		Retention: l.Retention,
		EntriesOf: l.Replication.FolderEntries,
		RecordOf:  l.TaskHolders.RecordOf,
		DB:        cfg.Distribution.DB,
		TextHolders: map[resource.Type]tree.TextHolder{
			resource.TypeArc:         arcText(l.Arc),
			resource.TypeCalculation: calculationText(l.Calculation),
		},
	}); !ok(err, nil) {
		return nil, err
	}
	if l.Impact, err = impact.OpenService(impact.ServiceConfig{
		RecordOf: l.TaskHolders.RecordOf,
		Names:    l.Resource.Names,
		Drops:    set.New(resource.TypeTask),
		Deleters: map[resource.Type]impact.Deleter{
			resource.TypeChannel:  channelDeleter(l.Channel, l.Tree),
			resource.TypeTask:     taskDeleter(l.Task, l.TaskStopper),
			resource.TypeArc:      uuidDeleter(l.Arc.PlanDelete, l.Arc.NewWriter),
			resource.TypeProject:  projectDeleter(l.Project, l.Tree),
			resource.TypeCoreLink: uuidDeleter(l.Link.PlanDelete, l.Link.NewWriter),
			resource.TypeSecret:   uuidDeleter(l.Secret.PlanDelete, l.Secret.NewWriter),
			resource.TypeUser:     userDeleter(l.User, l.Resource),
		},
	}); err != nil {
		return nil, err
	}
	// Every table that links to channels is open now.
	if err = policies.Check(cfg.Distribution.DB); err != nil {
		return nil, err
	}
	if err = l.Channel.Heal(ctx); err != nil {
		return nil, err
	}
	// Metrics creates channels at open, and only Declare may create them before Heal.
	if l.Metrics, err = metrics.OpenService(
		ctx,
		metrics.ServiceConfig{
			Instrumentation: cfg.Child("metrics"),
			DB:              cfg.Distribution.DB,
			Framer:          l.Framer,
			Channel:         l.Channel,
			Calculation:     l.Calculation,
			HostKey:         cfg.Distribution.Identity.HostKey,
			Storage:         cfg.Storage,
			Group:           l.Group,
			Status:          l.Status,
		},
	); !ok(err, l.Metrics) {
		return nil, err
	}
	// Every built-in channel is declared now, so the count holds only the channels
	// that the limit counts.
	if err := l.Channel.ReportLimit(ctx); err != nil {
		cfg.L.Error("failed to report the channel limit", zap.Error(err))
	}
	ok(nil, xio.NoFailCloserFunc(l.License.OnChange(
		func(context.Context, string) { l.Channel.RecheckLimit() },
	)))
	return l, nil
}

// rackedDevices are the resource types of the records that a rack's Driver connects
// to. When the Driver stops reporting, each of them gets the outage of its rack.
var rackedDevices = []resource.Type{
	resource.TypeNIChassis,
	resource.TypeNIDevice,
	resource.TypeOPCUAServer,
	resource.TypeModbusServer,
	resource.TypeLabjackDevice,
	resource.TypeHTTPServer,
	resource.TypeEtherCATMaster,
	resource.TypeEtherCATSlave,
	resource.TypeMqttBroker,
	resource.TypeKafkaCluster,
	resource.TypeSiftEnvironment,
	resource.TypeTCPServer,
	resource.TypeUDPSocket,
	resource.TypeSerialPort,
	resource.TypeCANBus,
	resource.TypeWebsocketServer,
	resource.TypeLogixController,
	resource.TypeRTSPCamera,
}

// movedDevices are the resource types that a policy on every legacy device also
// covers: the types that legacy devices move into, and UDP sockets, which replace UDP
// devices. A device moves when its service opens, or in a Composition migration that
// runs before the policy migration. The policy migration runs once per store, so the
// list must be complete before a stable release ships it.
var movedDevices = []resource.Type{
	resource.TypeNIChassis,
	resource.TypeNIDevice,
	resource.TypeEtherCATMaster,
	resource.TypeEtherCATSlave,
	resource.TypeOPCUAServer,
	resource.TypeModbusServer,
	resource.TypeCANBus,
	resource.TypeLabjackDevice,
	resource.TypeKafkaCluster,
	resource.TypeHTTPServer,
	resource.TypeMqttBroker,
	resource.TypeSiftEnvironment,
	resource.TypeSerialPort,
	resource.TypeTCPServer,
	resource.TypeUDPSocket,
}

// channelPolicies returns what a heal does with each reference to the channel table:
// the channels of line plots, logs, and video views, the display fields of schematics
// and tables, the lists, units, and read inputs of Arcs, and the reads, units, primary,
// and reset of calculations move onto the channel that takes the path, while the
// command fields of schematics and tables, the Arc inputs that can write, the records
// that holders names, statuses, tares, and calculation outputs keep the deleted key. A
// command field and an Arc input that can write keep it because a heal with no dialog,
// such as a create, must never send commands or Arc output to a channel that no person
// picked. The lists of an Arc only cache the channels that its text or functions name
// at each compile.
func channelPolicies(holders *taskconfig.Holders) tree.Policies {
	retarget, keep := tree.PolicyRetarget, tree.PolicyKeep
	return tree.Policies{
		Links: map[gorp.ReferenceID]tree.Policy{
			{Table: "schematic", Name: "nodes.config.channel"}:               retarget,
			{Table: "schematic", Name: "nodes.config.command_channel"}:       keep,
			{Table: "schematic", Name: "nodes.config.state_channel"}:         retarget,
			{Table: "schematic", Name: "nodes.config.commands.channel"}:      keep,
			{Table: "schematic", Name: "edges.config.states.source.command"}: keep,
			{Table: "schematic", Name: "edges.config.states.source.key"}:     retarget,
			{Table: "schematic", Name: "nodes.config.states.source.command"}: keep,
			{Table: "schematic", Name: "nodes.config.states.source.key"}:     retarget,
			{Table: "table", Name: "rows.cells.config.channel"}:              retarget,
			{Table: "table", Name: "rows.cells.config.command_channel"}:      keep,
			{Table: "table", Name: "rows.cells.config.state_channel"}:        retarget,
			{Table: "table", Name: "rows.cells.config.sparkline.channels"}:   retarget,
			{Table: "lineplot", Name: "channels"}:                            retarget,
			{Table: "log", Name: "channels.channel"}:                         retarget,
			{Table: "video", Name: "channel"}:                                retarget,
			{Table: "arc", Name: "reads"}:                                    retarget,
			{Table: "arc", Name: "writes"}:                                   retarget,
			{Table: "arc", Name: "write_inputs"}:                             keep,
			{Table: "arc", Name: "units.channel"}:                            retarget,
			{Table: "status", Name: "owner"}:                                 keep,
			{Table: "task", Name: "tares.channel"}:                           keep,
			{Table: "retention_rule", Name: "target"}:                        keep,
			{Table: "replication_rule", Name: "targets"}:                     keep,
			{Table: "replication_rule", Name: "except"}:                      keep,
			{Table: "calculation", Name: "output"}:                           keep,
			{Table: "calculation", Name: "reads"}:                            retarget,
			{Table: "calculation", Name: "units.channel"}:                    retarget,
			{Table: "calculation", Name: "primary"}:                          retarget,
			{Table: "calculation", Name: "operations.reset"}:                 retarget,
		},
		Kept: func(table string) bool {
			_, ok := holders.TaskOf(gorp.Target{Table: table})
			return ok
		},
	}
}

// holderName returns the function that names the record of a holder by its type and
// name, or by its type alone when it has no name.
func holderName(
	res *resource.Service,
	holders *taskconfig.Holders,
) calculation.HolderName {
	return func(
		ctx context.Context,
		snap gorp.Snapshot,
		holder gorp.Target,
	) (string, error) {
		id := holders.RecordOf(holder)
		noun := resource.Noun(id.Type)
		if !res.Provides(id.Type) {
			return noun, nil
		}
		names, err := res.Names(ctx, snap, []resource.ID{id})
		if err != nil || names[0] == "" {
			return noun, err
		}
		return fmt.Sprintf("%s %q", noun, names[0]), nil
	}
}

// streamedChannels is the reference of a Sift stream to the channels that it sends.
var streamedChannels = gorp.ReferenceID{
	Table: taskconfig.TableName(sift.StreamTaskType),
	Name:  "channels",
}

// channelViews are the references of the records that only show a channel to a person.
var channelViews = set.New(
	gorp.ReferenceID{Table: "schematic", Name: "nodes.config.channel"},
	gorp.ReferenceID{Table: "schematic", Name: "nodes.config.state_channel"},
	gorp.ReferenceID{Table: "schematic", Name: "nodes.config.states.source.key"},
	gorp.ReferenceID{Table: "schematic", Name: "edges.config.states.source.key"},
	gorp.ReferenceID{Table: "table", Name: "rows.cells.config.channel"},
	gorp.ReferenceID{Table: "table", Name: "rows.cells.config.state_channel"},
	gorp.ReferenceID{Table: "table", Name: "rows.cells.config.sparkline.channels"},
	gorp.ReferenceID{Table: "lineplot", Name: "channels"},
	gorp.ReferenceID{Table: "log", Name: "channels.channel"},
	gorp.ReferenceID{Table: "video", Name: "channel"},
)

// unlistStreamed returns the function that takes a channel out of the list of the Sift
// stream holder, whose configs streams stores.
func unlistStreamed(
	streams taskconfig.Store,
) func(context.Context, gorp.Tx, gorp.Target, channel.Key) error {
	return func(
		ctx context.Context,
		tx gorp.Tx,
		holder gorp.Target,
		ch channel.Key,
	) error {
		key, err := uuid.Parse(holder.Key)
		if err != nil {
			return err
		}
		data, err := streams.Read(ctx, tx, key)
		if err != nil {
			return err
		}
		listed, _ := data["channels"].([]any)
		data["channels"] = slices.DeleteFunc(listed, func(k any) bool {
			n, ok := k.(float64)
			return ok && channel.Key(n) == ch
		})
		rec, err := streams.Prepare(ctx, tx, key, "", data)
		if err != nil {
			return err
		}
		return rec.Write(ctx, tx)
	}
}

// channelDeleter returns the impact.Deleter of channels, which plans and deletes as
// channel.Service.PlanDelete and channel.Writer.DeletePlanned do, and lists the
// tombstones that a delete replaces as tree.Service.DeleteEntries does.
func channelDeleter(svc *channel.Service, t *tree.Service) impact.Deleter {
	return impact.Deleter{
		Plan: func(
			ctx context.Context,
			snap gorp.Snapshot,
			ids []resource.ID,
		) ([]resource.ID, gorp.DeleteEffects, error) {
			keys, err := channel.KeysFromResourceIDs(ids)
			if err != nil {
				return nil, gorp.DeleteEffects{}, err
			}
			removed, effects, err := svc.PlanDelete(ctx, snap, keys)
			if err != nil {
				return nil, gorp.DeleteEffects{}, err
			}
			return channel.ResourceIDsFromKeys(removed), effects, nil
		},
		Delete: func(
			ctx context.Context,
			tx gorp.Tx,
			removed []resource.ID,
			effects gorp.DeleteEffects,
		) error {
			keys, err := channel.KeysFromResourceIDs(removed)
			if err != nil {
				return err
			}
			return svc.NewWriter(tx).DeletePlanned(ctx, keys, effects)
		},
		Entries: t.DeleteEntries,
	}
}

// taskDeleter returns the impact.Deleter of tasks. A delete of tasks plans no effect on
// the records that hold them. A key that is not a UUID fails the plan as invalid. Its
// Stop stops the running tasks through stopper, as the task delete route does.
func taskDeleter(svc *task.Service, stopper *task.Stopper) impact.Deleter {
	return impact.Deleter{
		Plan: func(
			_ context.Context,
			_ gorp.Snapshot,
			ids []resource.ID,
		) ([]resource.ID, gorp.DeleteEffects, error) {
			for _, id := range ids {
				if _, err := resource.ParseUUIDKey(id); err != nil {
					return nil, gorp.DeleteEffects{}, err
				}
			}
			return ids, gorp.DeleteEffects{}, nil
		},
		Delete: func(
			ctx context.Context,
			tx gorp.Tx,
			removed []resource.ID,
			_ gorp.DeleteEffects,
		) error {
			keys, err := task.KeysFromResourceIDs(removed)
			if err != nil {
				return err
			}
			w := svc.NewWriter(tx)
			for _, k := range keys {
				if err := w.Delete(ctx, k, false); err != nil {
					return err
				}
			}
			return nil
		},
		Stop: func(ctx context.Context, removed []resource.ID) error {
			keys, err := task.KeysFromResourceIDs(removed)
			if err != nil {
				return err
			}
			return stopper.Stop(ctx, keys)
		},
	}
}

// uuidDeleter returns the impact.Deleter of a type whose keys are UUIDs, which plans a
// delete with plan and deletes with a writer that newWriter returns.
func uuidDeleter[W interface {
	Delete(ctx context.Context, keys ...uuid.UUID) error
}](
	plan func(context.Context, gorp.Snapshot, []uuid.UUID) (gorp.DeleteEffects, error),
	newWriter func(gorp.Tx) W,
) impact.Deleter {
	keysOf := func(ids []resource.ID) ([]uuid.UUID, error) {
		return lo.MapErr(ids, func(id resource.ID, _ int) (uuid.UUID, error) {
			return resource.ParseUUIDKey(id)
		})
	}
	return impact.Deleter{
		Plan: func(
			ctx context.Context,
			snap gorp.Snapshot,
			ids []resource.ID,
		) ([]resource.ID, gorp.DeleteEffects, error) {
			keys, err := keysOf(ids)
			if err != nil {
				return nil, gorp.DeleteEffects{}, err
			}
			effects, err := plan(ctx, snap, keys)
			if err != nil {
				return nil, gorp.DeleteEffects{}, err
			}
			return ids, effects, nil
		},
		Delete: func(
			ctx context.Context,
			tx gorp.Tx,
			removed []resource.ID,
			_ gorp.DeleteEffects,
		) error {
			keys, err := keysOf(removed)
			if err != nil {
				return err
			}
			return newWriter(tx).Delete(ctx, keys...)
		},
	}
}

// userDeleter returns the impact.Deleter of users. The logins of a user, such as its
// API keys and sessions, go with it. They are no resources, so the plan leaves them
// out.
func userDeleter(svc *user.Service, resources *resource.Service) impact.Deleter {
	return uuidDeleter(
		func(
			ctx context.Context,
			snap gorp.Snapshot,
			keys []user.Key,
		) (gorp.DeleteEffects, error) {
			effects, err := svc.PlanDelete(ctx, snap, keys)
			if err != nil {
				return gorp.DeleteEffects{}, err
			}
			effects.Cascades = lo.Filter(
				effects.Cascades,
				func(e gorp.DeleteEffect, _ int) bool {
					return resources.Provides(resource.Type(e.Holder.Table))
				},
			)
			return effects, nil
		},
		svc.NewWriter,
	)
}

// planProjectDelete returns the effects of the delete of the projects keys, less those
// on tombstones, and the keys of those tombstones.
func planProjectDelete(
	ctx context.Context,
	snap gorp.Snapshot,
	svc *project.Service,
	keys []project.Key,
) (gorp.DeleteEffects, []channel.Key, error) {
	effects, err := svc.PlanDelete(ctx, snap, keys)
	if err != nil {
		return gorp.DeleteEffects{}, nil, err
	}
	var dead []channel.Key
	effects.Cascades, dead, err = channel.WithoutTombstones(effects.Cascades)
	return effects, dead, err
}

// projectDeleter returns the impact.Deleter of projects. The delete of a project takes
// every record that the project holds, and the tombstones of its deleted channels,
// which t lists. impact.Service first deletes the channels, tasks, and Arcs of the
// project through their own deleters, so the data of the channels goes too. Delete
// cascades only the records that are left.
func projectDeleter(svc *project.Service, t *tree.Service) impact.Deleter {
	keysOf := func(ids []resource.ID) ([]project.Key, error) {
		keys := make([]project.Key, len(ids))
		for i, id := range ids {
			var err error
			if keys[i], err = project.KeyFromResourceID(id); err != nil {
				return nil, err
			}
		}
		return keys, nil
	}
	return impact.Deleter{
		Plan: func(
			ctx context.Context,
			snap gorp.Snapshot,
			ids []resource.ID,
		) ([]resource.ID, gorp.DeleteEffects, error) {
			keys, err := keysOf(ids)
			if err != nil {
				return nil, gorp.DeleteEffects{}, err
			}
			effects, _, err := planProjectDelete(ctx, snap, svc, keys)
			return ids, effects, err
		},
		Delete: func(
			ctx context.Context,
			tx gorp.Tx,
			removed []resource.ID,
			_ gorp.DeleteEffects,
		) error {
			keys, err := keysOf(removed)
			if err != nil {
				return err
			}
			return svc.NewWriter(tx).Delete(ctx, keys...)
		},
		Entries: func(
			ctx context.Context,
			snap gorp.Snapshot,
			removed []resource.ID,
			_ gorp.DeleteEffects,
		) ([]impact.Entry, error) {
			keys, err := keysOf(removed)
			if err != nil {
				return nil, err
			}
			_, dead, err := planProjectDelete(ctx, snap, svc, keys)
			if err != nil {
				return nil, err
			}
			return t.TombstoneEntries(ctx, snap, dead...)
		},
	}
}

// openSecretsFolder returns the folder at dir. It returns an error when dir is not a
// folder.
func openSecretsFolder(dir string) (fs.FS, error) {
	info, err := os.Stat(dir)
	if err != nil {
		return nil, errors.Wrap(err, "secrets folder")
	}
	if !info.IsDir() {
		return nil, errors.Newf("secrets folder %s is not a folder", dir)
	}
	return os.DirFS(dir), nil
}

// provisionRoot creates or updates the root user with the credentials of cfg and the
// role owner, and generates its password when it has none. It returns the user, and
// whether its password changed. It does nothing when cfg has no root credentials.
// When ctx ends, it returns the error of ctx before the next step.
func (l *Layer) provisionRoot(
	ctx context.Context,
	cfg LayerConfig,
	owner role.Key,
) (root user.User, passwordChanged bool, err error) {
	if cfg.RootCredentials.IsZero() {
		return user.User{}, false, nil
	}
	creds := cfg.RootCredentials
	if creds.Password == "" {
		creds.Password, err = generateRootPassword(
			ctx,
			cfg.Distribution.DB,
			l.Password,
			creds.Username,
		)
		if err = errors.Combine(err, ctx.Err()); err != nil {
			return user.User{}, false, err
		}
		if creds.Password != "" {
			err = publishRootPassword(cfg, creds)
			if err = errors.Combine(err, ctx.Err()); err != nil {
				return user.User{}, false, err
			}
			l.RootPasswordGenerated = true
		}
	}
	root, passwordChanged, err = user.ProvisionRoot(
		ctx,
		l.User,
		l.Password,
		creds,
		owner,
	)
	if err = errors.Combine(err, ctx.Err()); err != nil {
		return user.User{}, false, err
	}
	if passwordChanged && cfg.RootCredentials.Password != "" {
		cfg.L.Info(
			"rotated root user password to match the start settings",
			zap.String("username", cfg.RootCredentials.Username),
		)
	}
	if err = warnSharedRootPassword(ctx, cfg.L, l.Password, creds); err != nil {
		return user.User{}, false, err
	}
	return root, passwordChanged, nil
}

// generateRootPassword returns a random password when no password holds username in any
// letter case, or when a reset of the secrets key cleared the hash of the one that
// does. Otherwise it returns an empty password.
func generateRootPassword(
	ctx context.Context,
	db *gorp.DB,
	passwords *password.Service,
	username string,
) (string, error) {
	p, err := passwords.Find(ctx, db, username)
	if err != nil && !errors.Is(err, query.ErrNotFound) {
		return "", err
	}
	if len(p.Hash) > 0 {
		return "", nil
	}
	// 26 base32 characters (A-Z, 2-7) hold 130 random bits.
	return rand.Text(), nil
}

// publishRootPassword writes a generated root password to the owner-only
// RootPasswordFile, or reports it to ReportRootPassword when there is no file.
func publishRootPassword(cfg LayerConfig, creds auth.Credentials) error {
	if cfg.RootPasswordFile == "" {
		return cfg.ReportRootPassword(creds.Password)
	}
	if err := os.MkdirAll(filepath.Dir(cfg.RootPasswordFile), 0o700); err != nil {
		return err
	}
	if err := secret.WriteFile(cfg.RootPasswordFile, creds.Password); err != nil {
		return err
	}
	cfg.L.Info(
		"generated the root password. Change it after the first login, then delete "+
			"the file",
		zap.String("username", creds.Username),
		zap.String("file", cfg.RootPasswordFile),
	)
	return nil
}

// sharedRootPassword is the root password that every Core had before it generated one.
const sharedRootPassword = "seldon"

// warnSharedRootPassword logs a warning when the root password is sharedRootPassword.
// An empty creds.Password means the stored one.
func warnSharedRootPassword(
	ctx context.Context,
	l *alamos.Logger,
	passwords *password.Service,
	creds auth.Credentials,
) error {
	if creds.Password == sharedRootPassword {
		l.Warn(
			"the root password in the start settings is the old shared default. Set "+
				"another --password or password config key",
			zap.String("username", creds.Username),
		)
		return nil
	}
	if creds.Password != "" {
		return nil
	}
	creds.Password = sharedRootPassword
	_, err := passwords.Authenticate(ctx, auth.Proof{
		Variant: auth.PasswordProof{Credentials: creds},
	})
	if errors.Is(err, auth.ErrInvalidCredentials) {
		return nil
	}
	if err == nil {
		l.Warn(
			"the root password is the old shared default. Change it",
			zap.String("username", creds.Username),
		)
	}
	return err
}

// linePlotHandoff hands the line plot service to the channel data type hook, which can
// run on another goroutine before the service opens.
type linePlotHandoff struct {
	mu     sync.Mutex
	svc    *lineplot.Service
	missed []channel.Key
}

// get returns the line plot service, or nil and records key when it is not open.
func (h *linePlotHandoff) get(key channel.Key) *lineplot.Service {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.svc == nil {
		h.missed = append(h.missed, key)
	}
	return h.svc
}

// set hands over svc and returns the keys of the channels whose data types changed
// before it.
func (h *linePlotHandoff) set(svc *lineplot.Service) []channel.Key {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.svc = svc
	missed := h.missed
	h.missed = nil
	return missed
}
