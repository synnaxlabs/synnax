// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { connection } from "@synnaxlabs/client";
import { testClientParams } from "@synnaxlabs/client/testutil";
import { TimeSpan } from "@synnaxlabs/x";
import { renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { Synnax } from "@/synnax";

const LIVE_PARAMS: connection.CheckParams = {
  host: testClientParams().host,
  port: testClientParams().port,
  insecure: true,
};

describe("useCheckConnection", () => {
  it("should return null when params are absent", () => {
    const { result } = renderHook(() => Synnax.useCheckConnection(null));
    expect(result.current).toBeNull();
  });

  it("should resolve a success status against a live cluster", async () => {
    const { result } = renderHook(() => Synnax.useCheckConnection(LIVE_PARAMS));
    expect(result.current).toBeNull();
    await waitFor(() => expect(result.current?.variant).toEqual("success"));
  });

  it("should resolve an error status against a dead port", async () => {
    const { result } = renderHook(() =>
      Synnax.useCheckConnection({
        host: testClientParams().host,
        port: 9999,
        insecure: true,
      }),
    );
    await waitFor(() => expect(result.current?.variant).toEqual("error"));
  });

  it("should resolve an error status when insecure and secure disagree", async () => {
    const tls = { insecure: true, secure: true };
    const { result } = renderHook(() =>
      Synnax.useCheckConnection({ ...LIVE_PARAMS, ...tls }),
    );
    await waitFor(() => expect(result.current?.variant).toEqual("error"));
    expect(result.current?.description).toContain("insecure and secure disagree");
  });

  it("should keep checking on the interval while mounted", async () => {
    const { result } = renderHook(() =>
      Synnax.useCheckConnection(LIVE_PARAMS, TimeSpan.milliseconds(10)),
    );
    await waitFor(() => expect(result.current?.variant).toEqual("success"));
    const first = result.current;
    // A later poll replaces the status object, proving the loop keeps running.
    await waitFor(() => {
      expect(result.current?.variant).toEqual("success");
      expect(result.current).not.toBe(first);
    });
  });

  it("should not warn about the deprecated secure on each check", async () => {
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    const { insecure: _, ...address } = LIVE_PARAMS;
    const { result } = renderHook(() =>
      Synnax.useCheckConnection(
        // eslint-disable-next-line @typescript-eslint/no-deprecated
        { ...address, secure: false },
        TimeSpan.milliseconds(10),
      ),
    );
    const seen = new Set<connection.Status>();
    await waitFor(() => {
      if (result.current != null) seen.add(result.current);
      expect(seen.size).toBeGreaterThanOrEqual(3);
    });
    expect(warn).not.toHaveBeenCalled();
    warn.mockRestore();
  });

  it("should not re-run the check for structurally equal params", async () => {
    const { result, rerender } = renderHook(
      ({ params }: { params: connection.CheckParams }) =>
        Synnax.useCheckConnection(params),
      { initialProps: { params: LIVE_PARAMS } },
    );
    await waitFor(() => expect(result.current?.variant).toEqual("success"));
    rerender({ params: { ...LIVE_PARAMS } });
    expect(result.current?.variant).toEqual("success");
  });

  it("should re-run the check when params change", async () => {
    const { result, rerender } = renderHook(
      ({ params }: { params: connection.CheckParams }) =>
        Synnax.useCheckConnection(params),
      { initialProps: { params: LIVE_PARAMS } },
    );
    await waitFor(() => expect(result.current?.variant).toEqual("success"));
    rerender({
      params: { host: testClientParams().host, port: 9999 },
    });
    await waitFor(() => expect(result.current?.variant).toEqual("error"));
  });
});
