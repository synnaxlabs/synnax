// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package backup_test

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	"github.com/cockroachdb/pebble/v2/vfs"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/link/backup"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	xnet "github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

func TestBackup(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service Link Backup Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

// release is the version in the data of Core A. A Core in memory records none itself.
const release = "0.63.0"

// reserve is the free space at which the storage of a Core stops saving.
const reserve = telem.Gigabyte

// smallDisk is a file system on a disk whose free space a spec sets.
type smallDisk struct {
	vfs.FS
	free atomic.Uint64
}

// GetDiskUsage implements vfs.FS.
func (d *smallDisk) GetDiskUsage(string) (vfs.DiskUsage, error) {
	return vfs.DiskUsage{AvailBytes: d.free.Load()}, nil
}

// openCore is a Core with a name whose links run until the spec ends.
type openCore struct {
	*service.Layer
	db *gorp.DB
	// cluster is the key of the cluster of the Core.
	cluster uuid.UUID
	storage storagetestutil.Layer
	disk    *smallDisk
	// fs holds the backups. A spec sets which of its operations fail.
	fs *fstestutil.FaultyFS
}

func open(ctx SpecContext, name string) openCore {
	GinkgoHelper()
	c := openCore{
		disk: &smallDisk{FS: vfs.NewMem()}, fs: fstestutil.WrapFaultyFS(xfs.NewMem()),
	}
	c.disk.free.Store(uint64(telem.Terabyte))
	c.storage = DeferClose(storagetestutil.OpenLayer(
		GinkgoT().Context(),
		storage.LayerConfig{KVFS: c.disk, TSFS: c.fs, DiskReserve: new(reserve)},
	))
	node := testutil.NewNode(ctx, distribution.LayerConfig{Storage: c.storage.Layer})
	c.db, c.cluster = node.DB, node.Identity.Key
	c.Layer = MustOpenContext(layer.Open(ctx, node))
	Expect(c.db.WithTx(ctx, func(tx gorp.Tx) error {
		return c.Core.NewWriter(tx).Rename(ctx, name)
	})).To(Succeed())
	StartRun(c.Link.Run)
	return c
}

func createUser(ctx context.Context, c openCore, name string) user.User {
	GinkgoHelper()
	return MustSucceed(rbactestutil.CreateUser(
		ctx, c.db, c.RBAC, c.User, user.User{Name: name},
	))
}

// link stores a link of c with a secret of its own, which holds name as the API key.
func (c openCore) link(ctx context.Context, name string, v link.RouteVariant) link.Key {
	GinkgoHelper()
	l := link.Link{Name: name, Route: link.Route{Variant: v}}
	Expect(c.db.WithTx(ctx, func(tx gorp.Tx) error {
		s := secret.Secret{Variant: secret.StoredSecret{
			Base: secret.Base{Name: name},
		}}
		if err := c.Secret.NewWriter(tx).Create(ctx, &s, []byte(name)); err != nil {
			return err
		}
		l.Secret = s.Base().Key
		return c.Link.NewWriter(tx).Create(ctx, &l)
	})).To(Succeed())
	return l.Key
}

// linkStatus returns the status of the link of c with key.
func (c openCore) linkStatus(ctx context.Context, key link.Key) (link.Status, error) {
	var s link.Status
	err := c.Status.NewRetrieve[link.StatusDetails]().
		Where(status.MatchOwners[link.StatusDetails](link.ResourceID(key))).
		Entry(&s).
		Exec(ctx, c.db)
	return s, err
}

// coreA is the Core that is backed up, behind the routes that this needs.
type coreA struct {
	openCore
	server *httptest.Server
	// users holds the user that each API key logs in as. A Core takes only one
	// connection of a user.
	users map[string]user.User
	// up ends when cut ends every connection to this Core for good.
	up  context.Context
	cut context.CancelFunc
	// release is the release that a says it runs.
	release atomic.Pointer[string]
	// says is the key of the cluster that a says it is.
	says atomic.Pointer[uuid.UUID]
	// refused makes a refuse each login.
	refused atomic.Bool
	// answer answers a request for a backup.
	answer atomic.Pointer[http.HandlerFunc]
	// open counts the sessions with no scope that nobody closed.
	open atomic.Int32
	// asked counts the requests for a backup.
	asked atomic.Int32
}

func openCoreA(ctx SpecContext) *coreA {
	GinkgoHelper()
	a := &coreA{openCore: open(ctx, "Core A")}
	a.users = map[string]user.User{
		"Core A":       createUser(ctx, a.openCore, "Backup of Core B"),
		"Core A again": createUser(ctx, a.openCore, "Second backup of Core B"),
	}
	Expect(xfs.WriteFile(a.fs, "VERSION", []byte(release))).To(Succeed())
	a.release.Store(new(version.Get()))
	a.says.Store(&a.cluster)
	a.sendArchive()
	a.up, a.cut = context.WithCancel(GinkgoT().Context())
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/connectivity/check", a.check)
	mux.HandleFunc("POST /api/v1/auth/session/create", a.logIn)
	mux.HandleFunc("POST /api/v1/auth/session/delete", a.logOut)
	mux.HandleFunc("GET /api/v1/link/connect", a.connect)
	mux.HandleFunc("POST /api/v1/core/backup", a.backUp)
	a.server = httptest.NewServer(mux)
	DeferCleanup(a.server.Close)
	linked := &http.Server{Handler: mux, ReadHeaderTimeout: time.Minute}
	served := make(chan error, 1)
	go func() { served <- linked.Serve(a.Link.Listener()) }()
	DeferCleanup(func() {
		Expect(linked.Close()).To(Succeed())
		Eventually(served).Should(Receive(Or(
			MatchError(http.ErrServerClosed), MatchError(net.ErrClosed),
		)))
	})
	return a
}

func respond(w http.ResponseWriter, code int, body any) {
	GinkgoHelper()
	defer GinkgoRecover()
	w.Header().Set("Content-Type", json.Codec.ContentType())
	w.WriteHeader(code)
	Expect(json.Codec.EncodeStream(w, body)).To(Succeed())
}

func (a *coreA) check(w http.ResponseWriter, _ *http.Request) {
	respond(w, http.StatusOK, map[string]any{
		"node_version": *a.release.Load(), "cluster_key": *a.says.Load(),
	})
}

func (a *coreA) logIn(w http.ResponseWriter, r *http.Request) {
	GinkgoHelper()
	defer GinkgoRecover()
	if a.refused.Load() {
		refuse(w, auth.ErrInvalidCredentials)
		return
	}
	var req struct {
		Proof auth.Proof  `json:"proof"`
		Scope *auth.Scope `json:"scope"`
	}
	Expect(json.Codec.DecodeStream(r.Body, &req)).To(Succeed())
	proof, ok := req.Proof.Variant.(auth.APIKeyProof)
	Expect(ok).To(BeTrue())
	token := proof.Key
	if req.Scope == nil {
		token = "session"
		a.open.Add(1)
	}
	respond(w, http.StatusOK, map[string]any{
		"token":   token,
		"session": map[string]any{"key": uuid.New(), "scope": req.Scope},
		"user":    a.users[proof.Key],
	})
}

func (a *coreA) logOut(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") == "Bearer session" {
		a.open.Add(-1)
	}
	respond(w, http.StatusOK, struct{}{})
}

func (a *coreA) connect(w http.ResponseWriter, r *http.Request) {
	if a.up.Err() != nil {
		http.Error(w, "stopped", http.StatusServiceUnavailable)
		return
	}
	ctx, end := context.WithCancel(r.Context())
	defer end()
	defer context.AfterFunc(a.up, end)()
	key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if err := a.Link.Accept(w, r.WithContext(ctx), a.users[key].Key); err != nil {
		refuse(w, err)
	}
}

func (a *coreA) backUp(w http.ResponseWriter, r *http.Request) {
	GinkgoHelper()
	defer GinkgoRecover()
	a.asked.Add(1)
	Expect(r.Header.Get("Authorization")).To(Equal("Bearer session"))
	Expect(r.Header.Get("Accept")).To(Equal("application/x-tar"))
	// A server sees that its client is gone only after it read the body.
	MustSucceed(io.Copy(io.Discard, r.Body))
	(*a.answer.Load())(w, r)
}

// set makes h answer each later request for a backup.
func (a *coreA) set(h http.HandlerFunc) { a.answer.Store(&h) }

// sendArchive makes a answer with a backup of itself.
func (a *coreA) sendArchive() {
	a.set(func(w http.ResponseWriter, r *http.Request) {
		defer GinkgoRecover()
		Expect(a.Core.WriteBackup(r.Context(), w)).To(Succeed())
	})
}

// refuseWith makes a refuse with err.
func (a *coreA) refuseWith(err error) {
	a.set(func(w http.ResponseWriter, _ *http.Request) { refuse(w, err) })
}

func refuse(w http.ResponseWriter, err error) {
	codec := errors.NewCodec(
		auth.ErrorProvider(),
		freighter.ErrorProvider(),
		link.ErrorProvider(),
		query.ErrorProvider(),
		storage.ErrorProvider(),
		validate.ErrorProvider(),
	)
	respond(w, http.StatusBadRequest, codec.Encode(err, false))
}

// dial stores a link of c to a.
func (c openCore) dial(ctx context.Context, a *coreA) link.Key {
	GinkgoHelper()
	return c.link(ctx, "Core A", a.route())
}

// route returns the route to a.
func (a *coreA) route() link.DialRoute {
	GinkgoHelper()
	_, address, ok := strings.Cut(a.server.URL, "://")
	Expect(ok).To(BeTrue())
	return link.DialRoute{
		Address:   MustSucceed(xnet.Parse(address)),
		Transport: tls.Transport{Variant: tls.PlaintextTransport{}},
	}
}

// writeFile writes a file with the given name to the folder of the backups of the Core
// with the given cluster key.
func (c openCore) writeFile(of uuid.UUID, name string, data []byte) {
	GinkgoHelper()
	folder := MustSucceed(c.storage.Folder(path.Join("linked-backups", of.String())))
	Expect(xfs.WriteFile(folder, name, data)).To(Succeed())
}

// files returns the names of the files in the folder of the backups of the Core with
// the given cluster key.
func (c openCore) files(of uuid.UUID) []string {
	GinkgoHelper()
	folder := MustSucceed(c.storage.Folder(path.Join("linked-backups", of.String())))
	infos := MustSucceed(folder.List(""))
	names := make([]string, len(infos))
	for i, info := range infos {
		names[i] = info.Name()
	}
	return names
}

// newArchive returns a small whole backup of a Core on release.
func newArchive() []byte {
	GinkgoHelper()
	var buf bytes.Buffer
	w := tar.NewWriter(&buf)
	for _, f := range []struct{ name, body string }{
		{name: "kv/000001.sst", body: "records"}, {name: "VERSION", body: release},
	} {
		Expect(w.WriteHeader(&tar.Header{
			Name: f.name, Mode: 0o600, Size: int64(len(f.body)),
		})).To(Succeed())
		MustSucceed(io.WriteString(w, f.body))
	}
	Expect(w.Close()).To(Succeed())
	return buf.Bytes()
}

// at returns the key of a backup of the Core with the given cluster key from t, to the
// second.
func at(of uuid.UUID, t time.Time) backup.Key {
	return backup.Key{Core: of, Time: telem.NewTimeStamp(t.Truncate(time.Second))}
}
