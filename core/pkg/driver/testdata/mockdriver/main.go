// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package main

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

func main() {
	var (
		debug      bool
		configPath string
		statePath  string
	)
	args := os.Args[1:]
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "start", "--standalone", "--disable-sig-stop", "--no-color":
			continue
		case "--debug":
			debug = true
		case "--config":
			if i+1 < len(args) {
				i++
				configPath = args[i]
			}
		case "--state-file":
			if i+1 < len(args) {
				i++
				statePath = args[i]
			}
		}
	}

	if configPath != "" {
		if _, err := os.Stat(configPath); err != nil {
			fmt.Fprintf(
				os.Stderr,
				"E [mock] [main.go] config file not found: %s\n",
				configPath,
			)
			os.Exit(1)
		}
	}

	// MOCK_REMOVE_CONFIG removes the config file, so the Core fails to remove it.
	if os.Getenv("MOCK_REMOVE_CONFIG") == "1" {
		if err := os.Remove(configPath); err != nil {
			fmt.Fprintf(
				os.Stderr,
				"E [mock] [main.go] failed to remove config file: %v\n",
				err,
			)
			os.Exit(1)
		}
	}

	// Like the Driver, the mock keeps the state that it finds.
	if _, err := os.Stat(statePath); statePath != "" && os.IsNotExist(err) {
		if err := os.WriteFile(statePath, []byte("{}"), 0o644); err != nil {
			fmt.Fprintf(
				os.Stderr,
				"E [mock] [main.go] failed to write state file: %v\n",
				err,
			)
			os.Exit(1)
		}
	}

	// MOCK_ENV_DUMP_FILE receives the process environment, one variable per line.
	if path := os.Getenv("MOCK_ENV_DUMP_FILE"); path != "" {
		env := []byte(strings.Join(os.Environ(), "\n"))
		if err := os.WriteFile(path, env, 0o644); err != nil {
			fmt.Fprintf(
				os.Stderr,
				"E [mock] [main.go] failed to dump environment: %v\n",
				err,
			)
			os.Exit(1)
		}
	}

	// MOCK_LOADER_ERROR fails as a dynamic loader does: one unformatted line on stderr.
	// MOCK_LOADER_ERROR_FILE does the same once the file it names exists.
	_, loaderErrFileErr := os.Stat(os.Getenv("MOCK_LOADER_ERROR_FILE"))
	if os.Getenv("MOCK_LOADER_ERROR") == "1" || loaderErrFileErr == nil {
		fmt.Fprintln(
			os.Stderr,
			"driver: version `GLIBC_2.39' not found (required by driver)",
		)
		os.Exit(1)
	}

	// MOCK_CRASH_BANNER crashes before the first log line, as x::crash does.
	if os.Getenv("MOCK_CRASH_BANNER") == "1" {
		fmt.Fprintln(os.Stderr, "*** driver crashed: SIGSEGV (segmentation fault) ***")
		os.Exit(1)
	}

	// The real Driver logs before it registers its rack.
	fmt.Fprintln(os.Stdout, "I [mock] [main.go] loaded")

	if os.Getenv("MOCK_FAIL_START") == "1" {
		fmt.Fprintln(os.Stdout, "E [mock] [main.go] startup failure")
		os.Exit(1)
	}

	// MOCK_CRASH_COUNT_FILE points at a file holding the number of remaining startup
	// crashes. Each launch decrements it and exits non-zero until it reaches zero, so
	// the supervisor sees a run of unexpected exits across restarts before the driver
	// finally starts. Used to exercise restart/crash-loop behavior end-to-end.
	if path := os.Getenv("MOCK_CRASH_COUNT_FILE"); path != "" {
		remaining := 0
		if b, err := os.ReadFile(path); err == nil {
			remaining, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		}
		if remaining > 0 {
			if err := os.WriteFile(
				path,
				[]byte(strconv.Itoa(remaining-1)),
				0o644,
			); err != nil {
				fmt.Fprintf(
					os.Stderr,
					"E [mock] [main.go] failed to update crash count: %v\n",
					err,
				)
			}
			fmt.Fprintln(os.Stdout, "E [mock] [main.go] simulated startup crash")
			os.Exit(1)
		}
	}

	if os.Getenv("MOCK_LOG_ERROR") == "1" {
		fmt.Fprintln(os.Stdout, "E [mock] [main.go] task failed to configure")
	}

	if delayStr := os.Getenv("MOCK_DELAY_MS"); delayStr != "" {
		if ms, err := strconv.Atoi(delayStr); err == nil && ms > 0 {
			time.Sleep(time.Duration(ms) * time.Millisecond)
		}
	}

	if debug {
		fmt.Fprintln(os.Stdout, "D [mock] [main.go] debug mode enabled")
	}

	fmt.Fprintln(os.Stdout, "I [mock] [main.go] started successfully")

	if exitStr := os.Getenv("MOCK_EXIT_AFTER_MS"); exitStr != "" {
		if ms, err := strconv.Atoi(exitStr); err == nil && ms > 0 {
			go func() {
				time.Sleep(time.Duration(ms) * time.Millisecond)
				fmt.Fprintln(os.Stdout, "E [mock] [main.go] simulated crash")
				os.Exit(1)
			}()
		}
	}

	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		if scanner.Text() == "STOP" {
			fmt.Fprintln(os.Stdout, "I [mock] [main.go] received stop signal")
			os.Exit(0)
		}
	}
}
