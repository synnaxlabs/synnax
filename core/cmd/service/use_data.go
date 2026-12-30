// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows || darwin

package service

import (
	"context"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/samber/lo"
	"github.com/spf13/cobra"
	"github.com/synnaxlabs/synnax/cmd/service/internal/answer"
	"github.com/synnaxlabs/synnax/cmd/service/internal/move"
	"github.com/synnaxlabs/synnax/cmd/service/internal/older"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

const (
	// flagStop says that the person agreed to a stop of the older Core.
	flagStop = "stop"
	// stopTimeout is how long an older Core can take to stop.
	stopTimeout = 5 * time.Minute
	// firstByteTimeout is how long the data can take to come: the search for the
	// settings of the older Core, and its stop.
	firstByteTimeout = 2 * stopTimeout
)

func newSendDataCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "send-data <folder>",
		Short: "Send the data of a Core that a person started by hand",
		Long: "Writes the data in the folder and the settings of its Core to the " +
			"standard output, for the management tool. With --" + flagStop + ", the " +
			"command first stops a Core that works with the data. The folder stays as " +
			"it is.",
		Args:   cobra.ExactArgs(1),
		Hidden: true,
	}
	stop := addStopFlag(cmd)
	cmd.RunE = func(c *cobra.Command, args []string) error {
		// The tool shows the text of the error to a person.
		c.SilenceUsage, c.SilenceErrors = true, true
		// Without this, a write to a closed output ends the process with a signal.
		signal.Ignore(syscall.SIGPIPE)
		cfg, err := sendConfig(args[0], *stop)
		if err == nil {
			err = older.Send(c.Context(), c.OutOrStdout(), cfg)
		}
		// A tool that closed the output knows why from the other side.
		if err != nil && !errors.Is(err, older.ErrOutput) {
			c.PrintErrln(err)
		}
		return err
	}
	return cmd
}

func addStopFlag(cmd *cobra.Command) *bool {
	return cmd.Flags().Bool(flagStop, false, "Stop a Core that works with the data")
}

func sendConfig(folder string, stop bool) (older.SendConfig, error) {
	folder, err := filepath.Abs(folder)
	if err != nil {
		return older.SendConfig{}, err
	}
	cfg, state, err := olderConfig()
	if err != nil {
		return older.SendConfig{}, err
	}
	return older.SendConfig{
		Folder:      folder,
		Stop:        stop,
		Interrupt:   older.Interrupt,
		StopTimeout: stopTimeout,
		CheckRoom: func(size telem.Size) error {
			if state == nil || state.Data == "" {
				return nil
			}
			var reserve *telem.Size
			if state.Settings != nil {
				reserve = state.Settings.DiskReserve
			}
			above := filepath.Dir(state.Data)
			// This user can lack the right to see the folder. The other side checks
			// again.
			if _, err := os.Stat(above); err == nil {
				return storage.CheckRoom(above, size, reserve)
			}
			return nil
		},
		Config: cfg,
	}, nil
}

func newUseDataCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "use-data <folder>",
		Short: "Make the Core service work on with the data of an older Core",
		Long: "Copies the data of a Core that a person started by hand to a new folder " +
			"of the Core service, and takes over its settings, such as its address and " +
			"its license. The users and their passwords are in the data.\n\n" +
			"With --" + flagStop + ", the command first stops a Core that works with the " +
			"data, as Ctrl+C does. The copy can take hours for much data. The command " +
			"needs its terminal until the end. `synnax service status` shows the " +
			"progress in another one, and `synnax service move --cancel` gives up the " +
			"copy. When the Core cannot use the data, it goes back to its own.\n\n" +
			"The folder of the older Core stays as it is.",
		Args: cobra.MaximumNArgs(1),
	}
	stop := addStopFlag(cmd)
	id := answerFlag(cmd)
	cmd.RunE = func(c *cobra.Command, args []string) error {
		if (len(args) == 0) == (*id == "") {
			return validate.Errorf(
				"the command needs a folder, or none when it answers the tool",
			)
		}
		c.SilenceUsage = true
		// The end of a terminal must not end this process while the Core is stopped.
		ctx, end := signal.NotifyContext(
			c.Context(),
			os.Interrupt,
			syscall.SIGTERM,
			syscall.SIGHUP,
		)
		defer end()
		if *id == "" {
			return useFolder(ctx, c, args[0], *stop)
		}
		return answerRequest(c, *id, func(tool *answer.Conn) ([]byte, error) {
			open := func(ctx context.Context) io.Reader {
				return answer.NewStream(ctx, tool, firstByteTimeout)
			}
			return nil, useData(ctx, c.ErrOrStderr(), open)
		})
	}
	return cmd
}

// useData makes the Core service use the data in the stream that open returns.
func useData(
	ctx context.Context,
	w io.Writer,
	open func(context.Context) io.Reader,
) error {
	from, err := prepareMove(w)
	if err != nil {
		return err
	}
	return move.Receive(ctx, move.ReceiveConfig{
		From:         from,
		Open:         open,
		OpenFirewall: firewallSetter(),
		Config:       moveConfig(),
	})
}

// useFolder does the work of both processes that the management tool starts.
func useFolder(
	ctx context.Context,
	c *cobra.Command,
	folder string,
	stop bool,
) error {
	if err := requireAdministrator(); err != nil {
		return err
	}
	cfg, err := sendConfig(folder, stop)
	if err != nil {
		return err
	}
	found, err := older.Look(ctx, cfg.Config, cfg.Folder)
	if err != nil {
		return err
	}
	if found.Running && !stop {
		return errors.Newf(
			"a Core works with this data now. Add --%s to stop it, or stop it yourself",
			flagStop,
		)
	}
	c.Println("Copying the data. `synnax service status` shows the progress.")
	if err = receiveFolder(ctx, c.ErrOrStderr(), cfg); err == nil {
		c.Printf("The Core works with a copy of %s now.\n", cfg.Folder)
		return nil
	}
	if found.Running {
		now, lookErr := older.Look(c.Context(), cfg.Config, cfg.Folder)
		if lookErr == nil && !now.Running {
			c.Println(
				"The older Core is stopped now. To start it again, stop this Core first " +
					"with `synnax service stop`.",
			)
		}
	}
	return err
}

func receiveFolder(ctx context.Context, w io.Writer, cfg older.SendConfig) error {
	reader, writer := io.Pipe()
	var sending sync.WaitGroup
	err := useData(ctx, w, func(ctx context.Context) io.Reader {
		sending.Go(func() {
			// Close returns no error, and the reader gets the one of Send.
			lo.Must0(writer.CloseWithError(older.Send(ctx, writer, cfg)))
		})
		return reader
	})
	// Send can still wait for a reader.
	err = errors.Combine(err, reader.Close())
	sending.Wait()
	return err
}
