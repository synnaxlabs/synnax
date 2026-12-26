// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { connection, status } from "@synnaxlabs/client";
import { Synnax } from "@synnaxlabs/pluto";
import { screen } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { Connection } from "@/platform/connection";
import { renderWithStatus, UNLICENSED_STATUS, UNREACHABLE_STATUS } from "@/testutil";

const CONNECTED: connection.Status = {
  ...connection.DEFAULT_STATUS,
  variant: "success",
  message: "Connected",
};
const LOADING: connection.Status = {
  ...connection.DEFAULT_STATUS,
  variant: "loading",
  message: "Reconnecting",
};
const RUNNING = status.create({ variant: "success", message: "Running" });

const Probe = ({ last }: { last?: status.Status }): ReactElement => {
  const known = Connection.useKnownStatus(last);
  if (known == null) return <p>No status</p>;
  return <p>{[known.variant, known.message, known.description].join("|")}</p>;
};

const UNKNOWN =
  'disabled|Status unknown|The Console cannot reach the Core. The last status was "Running".';

describe("useKnownStatus", () => {
  it("should keep the status until the Core is unreachable", async () => {
    const { setStatus } = await renderWithStatus(<Probe last={RUNNING} />, {
      client: null,
      status: CONNECTED,
    });
    expect(screen.getByText("success|Running|")).toBeTruthy();
    setStatus(LOADING);
    expect(screen.getByText("success|Running|")).toBeTruthy();
    setStatus(UNREACHABLE_STATUS);
    expect(screen.getByText(UNKNOWN)).toBeTruthy();
  });

  it("should stay unknown through a retry, until the Core answers", async () => {
    const { setStatus } = await renderWithStatus(<Probe last={RUNNING} />, {
      client: null,
      status: UNREACHABLE_STATUS,
    });
    setStatus(LOADING);
    expect(screen.getByText(UNKNOWN)).toBeTruthy();
    setStatus(CONNECTED);
    expect(screen.getByText("success|Running|")).toBeTruthy();
  });

  it("should be unknown to a reader that mounts during a retry", async () => {
    const MountDuringRetry = (): ReactElement | null =>
      Synnax.useConnectionStatus().variant === "loading" ? (
        <Probe last={RUNNING} />
      ) : null;
    const { setStatus } = await renderWithStatus(<MountDuringRetry />, {
      client: null,
      status: UNREACHABLE_STATUS,
    });
    expect(screen.queryByText(UNKNOWN)).toBeNull();
    setStatus(LOADING);
    expect(screen.getByText(UNKNOWN)).toBeTruthy();
  });

  it("should keep the status when a Core that answers refuses the client", async () => {
    await renderWithStatus(<Probe last={RUNNING} />, {
      client: null,
      status: UNLICENSED_STATUS,
    });
    expect(screen.getByText("success|Running|")).toBeTruthy();
  });

  it("should keep a disabled status and a missing one", async () => {
    const notDeployed = status.create({
      variant: "disabled",
      message: "Task not deployed",
    });
    await renderWithStatus(
      <>
        <Probe last={notDeployed} />
        <Probe />
      </>,
      { client: null, status: UNREACHABLE_STATUS },
    );
    expect(screen.getByText("disabled|Task not deployed|")).toBeTruthy();
    expect(screen.getByText("No status")).toBeTruthy();
  });
});
