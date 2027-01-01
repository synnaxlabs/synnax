// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package remote_test

import (
	"context"
	"encoding/pem"
	"net/url"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

func TestRemote(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service Git Remote Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

// tokenOf returns the token settings of r.
func tokenOf(r remote.Remote) remote.TokenAuth {
	GinkgoHelper()
	auth, ok := r.Auth.Variant.(remote.TokenAuth)
	Expect(ok).To(BeTrue())
	return auth
}

// authorityOf returns the certificate of the authority that t trusts.
func authorityOf(t tls.TLS) certificate.Key {
	GinkgoHelper()
	trust, ok := t.ServerTrust.Variant.(tls.CertificateAuthorityServerTrust)
	Expect(ok).To(BeTrue())
	return trust.Certificate
}

// env is a remote service and the services it needs, with a clock and a ticker that
// the spec controls.
type env struct {
	db      *gorp.DB
	status  *status.Service
	secrets *secret.Service
	certs   *certificate.Service
	git     *git.Service
	svc     *remote.Service
	now     atomic.Int64
	ticks   chan time.Time
}

// openEnv opens an env on a new database. cfgs override the config of the service.
func openEnv(ctx context.Context, cfgs ...remote.ServiceConfig) *env {
	GinkgoHelper()
	db := DeferClose(gorp.Wrap(memkv.New()))
	StartRun(db.Run)
	stat := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
	return openEnvOn(ctx, db, stat, nil, cfgs...)
}

func openEnvOn(
	ctx context.Context,
	db *gorp.DB,
	stat *status.Service,
	sigs *signals.Provider,
	cfgs ...remote.ServiceConfig,
) *env {
	GinkgoHelper()
	e := &env{db: db, status: stat, ticks: make(chan time.Time)}
	e.now.Store(int64(telem.NewTimeStamp(
		time.Date(2026, time.December, 27, 18, 0, 0, 0, time.UTC),
	)))
	e.secrets = secrettestutil.OpenService(ctx, db)
	e.certs = MustOpen(certificate.OpenService(ctx, certificate.ServiceConfig{
		DB:      db,
		Secret:  e.secrets,
		Status:  stat,
		Rack:    secrettestutil.CoreRack,
		HostKey: 1,
	}))
	e.git = MustOpen(git.OpenService(ctx, git.ServiceConfig{DB: db}))
	e.svc = MustOpen(remote.OpenService(ctx, append([]remote.ServiceConfig{{
		DB:          db,
		Git:         e.git,
		Status:      stat,
		Secret:      e.secrets,
		Certificate: e.certs,
		Rack:        secrettestutil.CoreRack,
		Signals:     sigs,
		// Longer than a suite can take, so no spec fails on a slow computer.
		Silence: 24 * time.Hour,
		Now:     func() telem.TimeStamp { return telem.TimeStamp(e.now.Load()) },
		NewTicker: func(time.Duration) (<-chan time.Time, func()) {
			return e.ticks, func() {}
		},
	}}, cfgs...)...))
	return e
}

func (e *env) write(ctx context.Context, f func(remote.Writer) error) error {
	return e.db.WithTx(ctx, func(tx gorp.Tx) error { return f(e.svc.NewWriter(tx)) })
}

// create stores r and returns it with its key.
func (e *env) create(ctx context.Context, r remote.Remote) remote.Remote {
	GinkgoHelper()
	Expect(e.write(ctx, func(w remote.Writer) error {
		return w.Create(ctx, &r)
	})).To(Succeed())
	return r
}

func (e *env) apply(ctx context.Context, key remote.Key, acts ...remote.Action) error {
	return e.write(ctx, func(w remote.Writer) error {
		return w.Apply(ctx, key, acts...)
	})
}

// secret stores value in a new secret and returns its key.
func (e *env) secret(ctx context.Context, value string) secret.Key {
	GinkgoHelper()
	s := secret.Secret{Variant: secret.StoredSecret{
		Base: secret.Base{Name: uuid.New().String()},
	}}
	Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
		return e.secrets.NewWriter(tx).Create(ctx, &s, []byte(value))
	})).To(Succeed())
	return s.Base().Key
}

// createRack stores a rack under key.
func (e *env) createRack(ctx context.Context, key rack.Key) {
	GinkgoHelper()
	racks := MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[rack.Key, *rack.Rack]{
		DB:   e.db,
		Name: "rack",
	}))
	r := rack.Rack{Key: key, Name: "Stand 3"}
	Expect(racks.NewCreate().Entry(&r).Exec(ctx, e.db)).To(Succeed())
}

// trust stores the certificate of s and returns TLS settings that trust only it.
func (e *env) trust(ctx context.Context, s testutil.HTTPS) tls.TLS {
	GinkgoHelper()
	c := certificate.Certificate{Variant: certificate.StoredCertificate{
		Base: certificate.Base{Name: uuid.New().String()},
		Pem: string(pem.EncodeToMemory(&pem.Block{
			Type:  "CERTIFICATE",
			Bytes: s.Certificate().Raw,
		})),
	}}
	Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
		return e.certs.NewWriter(tx).Create(ctx, &c, nil)
	})).To(Succeed())
	return tls.TLS{ServerTrust: tls.ServerTrust{
		Variant: tls.CertificateAuthorityServerTrust{Certificate: c.Base().Key},
	}}
}

// viaToken returns a remote for the repository on s, with its password in a secret.
func (e *env) viaToken(ctx context.Context, s testutil.HTTPS) remote.Remote {
	GinkgoHelper()
	return newRemote(s.Repository(), remote.TokenAuth{
		TLS:      e.trust(ctx, s),
		Username: testutil.Username,
		Token:    e.secret(ctx, testutil.Password),
	})
}

func newRemote(u *url.URL, auth remote.AuthVariant) remote.Remote {
	return remote.Remote{
		URL:    u.String(),
		Branch: "main",
		Auth:   remote.Auth{Variant: auth},
	}
}

// tick lets the running service fetch again. It returns when the fetch before this one
// ended.
func (e *env) tick(ctx context.Context) {
	GinkgoHelper()
	Eventually(ctx, e.ticks).Should(BeSent(time.Time{}))
}

// lastStatus returns the status that the remote under key owns.
func (e *env) lastStatus(
	ctx context.Context,
	key remote.Key,
) (status.Status[any], error) {
	var s status.Status[any]
	err := e.status.NewRetrieve[any]().
		Where(status.MatchOwners[any](remote.ResourceID(key))).
		Entry(&s).
		Exec(ctx, e.db)
	return s, err
}

// expectStatus waits until the remote under key has a status with message.
func (e *env) expectStatus(
	ctx context.Context,
	key remote.Key,
	message string,
) status.Status[any] {
	GinkgoHelper()
	var s status.Status[any]
	Eventually(ctx, func(g Gomega) {
		var err error
		s, err = e.lastStatus(ctx, key)
		g.Expect(err).ToNot(HaveOccurred())
		g.Expect(s.Message).To(Equal(message), "%s", s.Description)
	}).Should(Succeed())
	return s
}
