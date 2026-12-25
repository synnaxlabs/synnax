// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package updater_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/update/internal/updater"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/release"
	releasetest "github.com/synnaxlabs/synnax/pkg/release/testutil"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetest "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/synnax/pkg/version"
	versiontest "github.com/synnaxlabs/synnax/pkg/version/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

func TestMain(m *testing.M) {
	versiontest.RunBinary()
	os.Exit(m.Run())
}

func TestUpdater(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Updater Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

// host is a computer with Core 0.60.0 and its service.
type host struct {
	cfg  updater.Config
	out  *bytes.Buffer
	data string
	// next is the binary of Core 0.61.0, which is not installed.
	next string
	// calls are the calls of the service, with the version of the installed Core.
	calls []string
	// seen are the updates that the state folder showed at each call.
	seen []installation.Update
	// stopErrs and onStart are what the next stops and starts do. A call after the
	// last succeeds.
	stopErrs []error
	onStart  []func() error
}

func newHost() *host {
	GinkgoHelper()
	dir := GinkgoT().TempDir()
	h := &host{
		out:  new(bytes.Buffer),
		data: filepath.Join(dir, "data"),
		next: filepath.Join(dir, "next.exe"),
	}
	h.cfg = updater.Config{
		Installation: installation.Installation{
			Binary: filepath.Join(dir, "synnax.exe"),
			Data:   h.data,
		},
		StateDir:   filepath.Join(dir, "state"),
		Stop:       h.stop,
		Start:      h.start,
		FinishUndo: h.finishUndo,
		Out:        h.out,
	}
	Expect(os.Mkdir(h.data, 0o700)).To(Succeed())
	h.put("VERSION", "0.60.0")
	versiontest.WriteBinary(h.cfg.Installation.Binary, "0.60.0")
	versiontest.WriteBinary(h.next, "0.61.0")
	return h
}

// put writes the file name of the data.
func (h *host) put(name, content string) {
	GinkgoHelper()
	Expect(os.WriteFile(filepath.Join(h.data, name), []byte(content), 0o600)).
		To(Succeed())
}

// dataVersion returns the version that the data records.
func (h *host) dataVersion() string {
	GinkgoHelper()
	return string(MustSucceed(
		os.ReadFile(filepath.Clean(filepath.Join(h.data, "VERSION"))),
	))
}

// backUp writes a backup of Core 0.60.0 with the given files to the data.
func (h *host) backUp(files ...string) {
	GinkgoHelper()
	storagetest.WriteBackup(h.data, "0000000001-0.60.0", files...)
}

// convert makes the last update one that converted the telemetry files.
func (h *host) convert() {
	GinkgoHelper()
	h.backUp("cesium/1/meta.json")
	Expect(os.Mkdir(filepath.Join(h.data, "cesium"), 0o700)).To(Succeed())
	// A head in the Cesium directory marks the pointer log.
	h.put(filepath.Join("cesium", "0000000000000001.head"), "")
}

// installed returns the version of the binary at path.
func installed(path string) string {
	GinkgoHelper()
	return MustSucceed(version.OfBinary(context.Background(), path))
}

func (h *host) installed() string {
	GinkgoHelper()
	return installed(h.cfg.Installation.Binary)
}

func (h *host) call(name string) {
	GinkgoHelper()
	h.calls = append(h.calls, name+" "+h.installed())
	if update := h.update(); update != nil {
		h.seen = append(h.seen, *update)
	}
}

func (h *host) stop() error {
	GinkgoHelper()
	h.call("stop")
	if len(h.stopErrs) == 0 {
		return nil
	}
	err := h.stopErrs[0]
	h.stopErrs = h.stopErrs[1:]
	return err
}

func (h *host) start(context.Context, io.Writer) error {
	GinkgoHelper()
	h.call("start")
	if len(h.onStart) == 0 {
		return nil
	}
	f := h.onStart[0]
	h.onStart = h.onStart[1:]
	return f()
}

func (h *host) finishUndo(_ context.Context, _ io.Writer, v string) error {
	GinkgoHelper()
	h.call("finish " + v)
	return nil
}

// update returns the last update in the state folder, without the times and the
// process, or nil when there is none.
func (h *host) update() *installation.Update {
	GinkgoHelper()
	if h.cfg.StateDir == "" {
		return nil
	}
	update := MustSucceed(installation.ReadUpdate(h.cfg.StateDir))
	if update != nil {
		update.Process, update.Started, update.Updated = 0, 0, 0
	}
	return update
}

// steps returns the steps that the state folder showed.
func (h *host) steps() []installation.UpdateStep {
	steps := make([]installation.UpdateStep, len(h.seen))
	for i, update := range h.seen {
		steps[i] = update.Step
	}
	return steps
}

// file returns the binary of Core 0.61.0.
func (h *host) file() updater.File {
	GinkgoHelper()
	return updater.File{
		Name:    h.next,
		Content: MustOpen(os.Open(filepath.Clean(h.next))),
	}
}

// publish makes the updater download from a server that has only the release of Core v
// for this computer, with the signed binary next.
func (h *host) publish(v string) {
	GinkgoHelper()
	platform := release.Platform(runtime.GOOS)
	if runtime.GOOS == "darwin" {
		platform = release.MacOS
	}
	name := release.File{Product: release.Core, Version: v, Platform: platform}.Name()
	core := MustSucceed(os.ReadFile(filepath.Clean(h.next)))
	signer, path := releasetest.NewSigner(), "/core/v"+v+"/"+name
	files := map[string][]byte{
		path:              core,
		path + ".ed25519": signer.SignEd25519("1", name, v, core),
		path + ".mldsa":   signer.SignMLDSA("1", name, v, core),
	}
	server := httptest.NewServer(http.HandlerFunc(func(
		w http.ResponseWriter,
		r *http.Request,
	) {
		file, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(file))
	}))
	DeferCleanup(server.Close)
	h.cfg.Release = release.DefaultConfig
	h.cfg.Release.URL = server.URL
	h.cfg.Release.Ed25519Keys = map[string]string{"1": signer.Ed25519Key}
	h.cfg.Release.MLDSAKeys = map[string]string{"1": signer.MLDSAKey}
}

// open gives f the backups of the data.
func (h *host) open(f func(*storage.Backups) error) error {
	backups, err := storage.NewBackups(storage.BackupsConfig{Dirname: h.data})
	if err != nil {
		return err
	}
	return f(backups)
}

// record writes that the Core records something, as the process of this suite.
func (h *host) record() {
	GinkgoHelper()
	reporter := MustSucceed(installation.OpenReporter(installation.ReporterConfig{
		Dir:     h.cfg.StateDir,
		Version: "0.60.0",
	}))
	reporter.Activities([]installation.Activity{{Variant: installation.WriterActivity{
		BaseActivity: installation.BaseActivity{Name: "Notebook"},
	}}})
	DeferCleanup(func() { reporter.Close(nil) })
	Eventually(func() (int, error) {
		state, err := installation.ReadState(h.cfg.StateDir)
		if err != nil || state == nil {
			return 0, err
		}
		return len(state.Activities), nil
	}).WithTimeout(time.Minute).Should(Equal(1))
}
