// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows

package scm_test

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/synnax/cmd/service/internal/scm"
	"github.com/synnaxlabs/synnax/cmd/service/internal/session"
	"github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
)

// bindDefaults gives each setting its default, which synnax service install writes to
// the config file.
func bindDefaults() error {
	cmd := &cobra.Command{}
	start.AddFlags(cmd)
	return viper.BindPFlags(cmd.Flags())
}

// envRefuse makes each call of the management tool fail.
const envRefuse = "SYNNAX_TEST_SCM_REFUSE"

// restartFile is the file that the Core of a spec makes, beside its config file, when a
// user asks for a restart.
const restartFile = "restart"

// jobArg is the first argument of the test binary when it does a scm.Job. The next ones
// are the name of the job and the file in which it writes the ID of its session.
const jobArg = "job"

// doJob is the work of the job of a spec. It goes on until the spec removes the file at
// path, and then fails.
func doJob(path string) error {
	var session uint32
	if err := windows.ProcessIdToSessionId(
		windows.GetCurrentProcessId(),
		&session,
	); err != nil {
		return err
	}
	folder, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return err
	}
	name := filepath.Base(path)
	err = folder.WriteFile(name, []byte(strconv.Itoa(int(session))), 0o600)
	for err == nil {
		time.Sleep(10 * time.Millisecond)
		_, err = folder.Stat(name)
	}
	return errors.Combine(err, folder.Close())
}

// TestMain acts as the management tool when a Tool starts a copy of the test binary. It
// runs the Core when Windows starts the test binary as a service, so a spec can install
// a real service without a Core binary. The arguments are the name of the service, its
// config file, and its state folder.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && slices.Contains(
		[]string{"register", "unregister"},
		os.Args[1],
	) {
		if os.Getenv(envRefuse) != "" {
			log.Fatal("no rights")
		}
		os.Exit(0)
	}
	isService, err := svc.IsWindowsService()
	if err != nil || !isService {
		os.Exit(m.Run())
	}
	if os.Args[1] == jobArg {
		if err = (scm.Job{Name: os.Args[2]}).Run(
			func() error { return doJob(os.Args[3]) },
		); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	msgpack.RegisterUUID()
	if err = errors.Combine(
		bindDefaults(),
		// The account of the service has a cache folder that an installed Core uses.
		os.Setenv("LocalAppData", filepath.Dir(os.Args[2])),
	); err != nil {
		os.Exit(1)
	}
	service := scm.Service{Name: os.Args[1]}
	if err = svc.Run(service.Name, scm.NewHandler(context.Background(), session.Config{
		Path:     os.Args[2],
		StateDir: os.Args[3],
		Starting: service.RestartAfterError,
		Ready:    func(context.Context) error { return service.Configure() },
		GoBack: func(context.Context, string) (*installation.GoBack, error) {
			return nil, nil
		},
		Resume: func(context.Context) error { return nil },
		// The file tells the spec that the request came.
		Restart: func() error {
			folder, err := os.OpenRoot(filepath.Dir(os.Args[2]))
			if err != nil {
				return err
			}
			return errors.Combine(
				folder.WriteFile(restartFile, nil, 0o600),
				folder.Close(),
			)
		},
	})); err != nil {
		os.Exit(1)
	}
}
