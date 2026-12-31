// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package http_test

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/auth/session"
	apibackup "github.com/synnaxlabs/synnax/pkg/api/link/backup"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/core"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/link/backup"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	httptestutil "github.com/synnaxlabs/x/http/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/lifetime"
	xnet "github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// linkedCore is a whole Core behind its own server.
type linkedCore struct {
	*service.Layer
	server *httptest.Server
	creds  auth.Credentials
	db     *gorp.DB
	// cluster is the cluster key of the Core.
	cluster uuid.UUID
	// ownRack runs the tasks of the Core itself, not those of its Driver.
	ownRack rack.Key
}

// openLinkedCore opens a Core with the given name, and runs its services, its tasks,
// and its server until the spec ends.
func openLinkedCore(ctx SpecContext, name string) linkedCore {
	GinkgoHelper()
	node := testutil.NewNode(ctx)
	c := linkedCore{
		creds: auth.Credentials{
			Username: "root",
			Password: "synnax-password",
		},
		db:      node.DB,
		cluster: node.Identity.Key,
	}
	api, svc := openLicensedOn(ctx, node, c.creds)
	c.Layer = svc
	c.ownRack = MustSucceed(svc.Rack.RetrieveOrCreateEmbedded(
		ctx, fmt.Sprintf("Node %d", node.Identity.HostKey),
	)).Key
	router := bindRouter(api)
	c.server = httptest.NewServer(router)
	DeferCleanup(c.server.Close)
	// The other Core calls through the connection of the link, as a server of a whole
	// Core serves it.
	linked := &http.Server{Handler: router, ReadHeaderTimeout: time.Minute}
	served := make(chan error, 1)
	go func() { served <- linked.Serve(svc.Link.Listener()) }()
	DeferCleanup(func() {
		Expect(linked.Close()).To(Succeed())
		Eventually(served).Should(Receive(Or(
			MatchError(http.ErrServerClosed), MatchError(net.ErrClosed),
		)))
	})
	lifetimes := lifetime.NewStack()
	lifetimes.Go(
		svc.Start(GinkgoT().Context(), lifetimes), "router", router.Run, nil,
	)
	if !svc.AwaitReady(ctx, lifetimes) {
		// Stop returns the error of the lifetime that ended first.
		Expect(lifetimes.Stop(ctx)).To(Succeed())
		Fail(name + " was not ready in time")
	}
	DeferCleanup(func(ctx SpecContext) {
		Expect(lifetimes.Stop(ctx)).To(Succeed())
	})
	c.write(ctx, func(tx gorp.Tx) error {
		return svc.Core.NewWriter(tx).Rename(ctx, name)
	})
	return c
}

func (c linkedCore) write(ctx SpecContext, f func(gorp.Tx) error) {
	GinkgoHelper()
	Expect(c.db.WithTx(ctx, f)).To(Succeed())
}

// start sends a start of t to c, as a client does.
func (c linkedCore) start(ctx SpecContext, t task.Task) {
	GinkgoHelper()
	key := c.Task.CommandChannelKey()
	w := MustSucceed(c.Framer.OpenWriter(ctx, framer.WriterConfig{
		Keys:           channel.Keys{key},
		Start:          telem.Now(),
		ControlSubject: control.Subject{Name: "person"},
	}))
	Expect(w.Write(frame.NewUnary(key, MustSucceed(telem.NewJSONSeriesV(
		task.Command{Task: t.Key, Type: "start", Key: "start"},
	))))).To(BeTrue())
	Expect(w.Close()).To(Succeed())
}

// statusOf returns the status of owner on c, for the message of a failed spec.
func (c linkedCore) statusOf[D any](ctx SpecContext, owner resource.ID) string {
	GinkgoHelper()
	var s status.Status[D]
	Expect(c.Status.NewRetrieve[D]().
		Where(status.MatchOwners[D](owner)).
		Entry(&s).
		Exec(ctx, c.db)).To(Succeed())
	return fmt.Sprintf("status of %s: %s: %s", owner, s.Message, s.Description)
}

// token logs in as the administrator of c.
func (c linkedCore) token() string {
	GinkgoHelper()
	var login session.CreateResponse
	res := postJSON(
		c.server.Config.Handler,
		"/api/v1/auth/session/create",
		nil,
		session.CreateRequest{Proof: auth.Proof{
			Variant: auth.PasswordProof{Credentials: c.creds},
		}},
	)
	Expect(json.Unmarshal(res.Body, &login)).To(Succeed())
	return login.Token
}

// post sends body to path as the administrator of c.
func (c linkedCore) post(path, accept string, body any) httptestutil.Response {
	GinkgoHelper()
	return postJSON(c.server.Config.Handler, path, map[string]string{
		"Authorization": "Bearer " + c.token(),
		"Accept":        accept,
	}, body)
}

// linkTo links c to other as the administrator of other, and returns the link of c.
func (c linkedCore) linkTo(ctx SpecContext, other linkedCore) link.Key {
	GinkgoHelper()
	root, apiKey := other.rootKey(ctx)
	other.storeLink(ctx, "Core B", "unused", link.AnswerRoute{User: root})
	return c.storeLink(ctx, "Core A", apiKey, dialRoute(other.server.URL))
}

// rootKey returns the administrator of c and a new API key of that user.
func (c linkedCore) rootKey(ctx SpecContext) (root user.Key, apiKey string) {
	GinkgoHelper()
	var u user.User
	Expect(c.User.NewRetrieve().
		Where(user.MatchRootUser(true)).
		Entry(&u).
		Exec(ctx, c.db)).To(Succeed())
	c.write(ctx, func(tx gorp.Tx) (err error) {
		_, apiKey, err = c.APIKey.NewWriter(tx).Create(
			ctx, u.ResourceID(), "Linked Core", apikey.Expiry{
				Variant: apikey.LongestExpiry{},
			},
		)
		return err
	})
	return u.Key, apiKey
}

// storeLink stores a link of c with an API key, and returns its key.
func (c linkedCore) storeLink(
	ctx SpecContext,
	name, apiKey string,
	v link.RouteVariant,
) link.Key {
	GinkgoHelper()
	l := link.Link{Name: name, Route: link.Route{Variant: v}}
	c.write(ctx, func(tx gorp.Tx) error {
		s := secret.Secret{Variant: secret.StoredSecret{Base: secret.Base{Name: name}}}
		if err := c.Secret.NewWriter(tx).Create(ctx, &s, []byte(apiKey)); err != nil {
			return err
		}
		l.Secret = s.Base().Key
		return c.Link.NewWriter(tx).Create(ctx, &l)
	})
	return l.Key
}

// dialRoute returns the route to the Core at url, without TLS.
func dialRoute(url string) link.DialRoute {
	GinkgoHelper()
	return link.DialRoute{
		Address:   MustSucceed(xnet.Parse(strings.TrimPrefix(url, "http://"))),
		Transport: tls.Transport{Variant: tls.PlaintextTransport{}},
	}
}

var _ = Describe("Link backup", func() {
	It("Should keep a backup of a linked Core that opens as that Core", func(
		ctx SpecContext,
	) {
		coreA := openLinkedCore(ctx, "Core A")
		coreB := openLinkedCore(ctx, "Core B")
		key := coreB.linkTo(ctx, coreA)

		By("Making the first backup when the task starts")
		t := task.Task{
			Name: "Backups of Core A",
			Type: "link_backup",
			Rack: new(coreB.ownRack),
			Config: MustSucceed(msgpack.NewEncodedJSON(backup.TaskConfig{
				Link:     key,
				Interval: 24 * telem.Hour,
				Keep:     2,
			})),
		}
		coreB.write(ctx, func(tx gorp.Tx) error {
			return coreB.Task.NewWriter(tx).Create(ctx, &t)
		})
		coreB.start(ctx, t)
		var stored []backup.Backup
		retrieve := func() ([]backup.Backup, error) {
			var res apibackup.RetrieveResponse
			got := coreB.post(
				"/api/v1/link/backup/retrieve", "application/json", struct{}{},
			)
			err := json.Unmarshal(got.Body, &res)
			return res.Backups, err
		}
		Eventually(retrieve).WithTimeout(30*time.Second).
			WithPolling(100*time.Millisecond).
			Should(
				And(HaveLen(1), HaveEach(HaveField("Name", "Core A"))),
				func() string {
					return coreB.statusOf[task.StatusDetails](ctx, t.ResourceID()) +
						"\n" +
						coreB.statusOf[link.StatusDetails](ctx, link.ResourceID(key))
				},
			)
		stored = MustSucceed(retrieve())
		Expect(stored[0].Link).To(Equal(key))

		By("Downloading it from the Core that is left")
		got := coreB.post(
			"/api/v1/link/backup/download", "application/x-tar", stored[0].Key,
		)
		Expect(got.StatusCode).To(Equal(http.StatusOK), string(got.Body))
		Expect(got.Header.Get("Content-Type")).To(Equal("application/x-tar"))
		Expect(got.Body).To(HaveLen(int(stored[0].Size)))
		Expect(storage.CheckBackup(bytes.NewReader(got.Body))).
			To(Equal(stored[0].Version))

		By("Opening it in a new data folder")
		dir := GinkgoT().TempDir()
		unpackBackup(dir, got.Body)
		restored := DeferClose(storagetestutil.OpenLayer(
			GinkgoT().Context(),
			storage.LayerConfig{Dirname: dir, InMemory: new(false), Version: "0.0.0"},
		))
		node := testutil.NewNode(ctx, distribution.LayerConfig{Storage: restored.Layer})
		cores := MustOpen(core.OpenService(ctx, core.ServiceConfig{
			DB: node.DB, Storage: restored.Layer, Key: node.Identity.Key,
		}))
		Expect(node.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
			name, named, err := cores.Name(ctx, snap)
			Expect(named).To(BeTrue())
			Expect(name).To(Equal("Core A"))
			return err
		})).To(Succeed())

		By("Deleting it")
		got = coreB.post(
			"/api/v1/link/backup/delete",
			"application/json",
			apibackup.DeleteRequest{Backups: []backup.Key{stored[0].Key}},
		)
		Expect(got.StatusCode).To(Equal(http.StatusOK), string(got.Body))
		Expect(retrieve()).To(BeEmpty())
		got = coreB.post(
			"/api/v1/link/backup/download", "application/x-tar", stored[0].Key,
		)
		Expect(got.StatusCode).To(Equal(http.StatusBadRequest))
		Expect(got.Header.Get("Content-Type")).To(Equal("application/json"))
	}, SpecTimeout(time.Minute))
})

// unpackBackup writes the files of the archive to dir.
func unpackBackup(dir string, archive []byte) {
	GinkgoHelper()
	to := MustSucceed(xfs.Default.Sub(dir))
	r := tar.NewReader(bytes.NewReader(archive))
	for {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			return
		}
		name := filepath.FromSlash(MustSucceed(h, err).Name)
		if h.FileInfo().IsDir() {
			MustSucceed(to.Sub(name))
			continue
		}
		MustSucceed(to.Sub(filepath.Dir(name)))
		Expect(xfs.WriteFile(to, name, MustSucceed(io.ReadAll(r)))).To(Succeed())
	}
}
