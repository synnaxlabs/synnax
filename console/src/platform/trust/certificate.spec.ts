// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { scheduler } from "@synnaxlabs/x";
import { clearMocks, mockIPC } from "@tauri-apps/api/mocks";
import { act, cleanup, renderHook, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const mocks = vi.hoisted((): { engine: "web" | "tauri"; coreEmbedded?: boolean } => ({
  engine: "tauri",
}));

vi.mock("@/session/runtime", async (importOriginal) => {
  const { mockRuntimeEngine } = await import("@/testutil/runtime");
  return await mockRuntimeEngine(importOriginal, mocks);
});

import { Trust } from "@/platform/trust";

const CA = "a1".repeat(32);
const REACH = { host: "core.lan", port: 9090, insecure: false };

/** Answers each read of a certificate, and records its arguments. */
const answerCertificate = (answer: () => unknown): unknown[] => {
  const reads: unknown[] = [];
  mockIPC((cmd, args) => {
    if (cmd !== "core_certificate") return undefined;
    reads.push(args);
    return answer();
  });
  return reads;
};

const refuse = (): never => {
  throw new Error("connection refused");
};

beforeEach(() => {
  mocks.engine = "tauri";
  mocks.coreEmbedded = undefined;
});

// Unmount first, so that a late effect does not call the cleared mock.
afterEach(() => {
  cleanup();
  clearMocks();
});

describe("Trust.retrieve", () => {
  it("should read the certificate at the address, with the accepted CA", async () => {
    const reads = answerCertificate(() => ({ state: "trusted" }));
    expect(await Trust.retrieve({ ...REACH, ca: CA })).toEqual({
      state: "trusted",
    });
    expect(reads).toEqual([{ host: "core.lan", port: 9090, accepted: CA }]);
  });

  it("should read the certificate of another computer saved without TLS", async () => {
    answerCertificate(() => ({ state: "unknown", ca: CA }));
    expect(await Trust.retrieve({ ...REACH, insecure: true })).toEqual({
      state: "unknown",
      ca: CA,
    });
  });

  it("should give nothing for a Core that does not answer", async () => {
    vi.spyOn(console, "warn").mockImplementation(() => {});
    answerCertificate(refuse);
    expect(await Trust.retrieve(REACH)).toBeUndefined();
  });

  it("should give nothing for an answer that it does not know", async () => {
    vi.spyOn(console, "warn").mockImplementation(() => {});
    answerCertificate(() => ({ state: "splendid" }));
    expect(await Trust.retrieve(REACH)).toBeUndefined();
  });

  it.each([
    ["a CNSA 2.0 Core", { ...REACH, cnsa2: true }],
    ["this computer without TLS", { ...REACH, host: "localhost", insecure: true }],
    ["no Core", undefined],
  ])("should not read the certificate of %s", async (_, core) => {
    const reads = answerCertificate(() => ({ state: "trusted" }));
    expect(await Trust.retrieve(core)).toBeUndefined();
    expect(reads).toEqual([]);
  });

  it("should leave the certificate to the browser on the web", async () => {
    mocks.engine = "web";
    const reads = answerCertificate(() => ({ state: "trusted" }));
    expect(await Trust.retrieve(REACH)).toBeUndefined();
    expect(reads).toEqual([]);
  });
});

describe("in Synnax Desktop", () => {
  beforeEach(() => {
    mocks.coreEmbedded = true;
  });

  it("should not read the certificate of the Core that it runs", async () => {
    const reads = answerCertificate(() => ({ state: "trusted" }));
    const embedded = { ...REACH, host: "127.0.0.1", insecure: true };
    expect(await Trust.retrieve(embedded)).toBeUndefined();
    const { result } = renderHook(() => Trust.use(embedded));
    expect(result.current.pending).toBe(false);
    expect(reads).toEqual([]);
  });

  it("should read the certificate of another Core", async () => {
    const reads = answerCertificate(() => ({ state: "trusted" }));
    expect(await Trust.retrieve({ ...REACH, ca: CA })).toEqual({ state: "trusted" });
    expect(reads).toEqual([{ host: "core.lan", port: 9090, accepted: CA }]);
  });
});

describe("Trust.use", () => {
  it("should read again on a retry and keep the last answer meanwhile", async () => {
    let answer: unknown = { state: "changed" };
    const reads = answerCertificate(() => answer);
    const { result } = renderHook(() => Trust.use({ ...REACH, ca: CA }));
    expect(result.current).toMatchObject({ pending: true });
    await waitFor(() => expect(result.current.certificate?.state).toBe("changed"));
    answer = { state: "trusted" };
    act(() => result.current.retry());
    expect(result.current).toMatchObject({
      certificate: { state: "changed" },
      pending: true,
    });
    await waitFor(() => expect(result.current.certificate?.state).toBe("trusted"));
    expect(result.current.pending).toBe(false);
    expect(reads).toHaveLength(2);
  });

  it("should not give the answer for one Core to another", async () => {
    answerCertificate(() => ({ state: "changed" }));
    const { result, rerender } = renderHook((core) => Trust.use(core), {
      initialProps: REACH,
    });
    await waitFor(() => expect(result.current.certificate?.state).toBe("changed"));
    rerender({ ...REACH, host: "other.lan" });
    expect(result.current).toMatchObject({ pending: true });
    expect(result.current.certificate).toBeUndefined();
  });

  it("should not read after it unmounts", async () => {
    const reads = answerCertificate(() => ({ state: "trusted" }));
    const { unmount } = renderHook(() => Trust.use(REACH));
    unmount();
    await scheduler.nextTask();
    expect(reads).toEqual([]);
  });

  it("should read nothing while it is not enabled", () => {
    const reads = answerCertificate(() => ({ state: "trusted" }));
    const { result } = renderHook(() => Trust.use(REACH, false));
    expect(result.current).toMatchObject({ pending: false });
    expect(reads).toEqual([]);
  });
});

describe("Trust.statusOf", () => {
  it.each<[Trust.Certificate, string, RegExp]>([
    [
      { state: "unknown", ca: CA },
      "Certificate not accepted yet",
      /Compare its certificate code/,
    ],
    [
      { state: "changed" },
      "The certificate of the Core changed",
      /Another computer may answer in its place/,
    ],
    [
      { state: "no_ca" },
      "The certificate of the Core is not trusted",
      /there is no code to compare\. .* see "Install certificates" at docs\.synnaxlabs/,
    ],
    [{ state: "expired" }, "The certificate of the Core ended", /is too old/],
    [
      { state: "not_yet_valid" },
      "The certificate of the Core is not valid yet",
      /Correct the date and time/,
    ],
    [
      { state: "wrong_host" },
      "The certificate of the Core is for another address",
      /does not cover core\.lan/,
    ],
    [{ state: "revoked" }, "The certificate of the Core was withdrawn", /withdrew it/],
    [
      { state: "invalid", error: "bad signature" },
      "The certificate of the Core is not valid",
      /core\.lan:9090: bad signature\.$/,
    ],
    [
      { state: "invalid", error: "Bad signature." },
      "The certificate of the Core is not valid",
      /core\.lan:9090: Bad signature\.$/,
    ],
  ])("should explain %o", (certificate, message, description) => {
    expect(Trust.statusOf(REACH, certificate)).toMatchObject({
      variant: "error",
      message,
      description: expect.stringMatching(description),
      details: { reason: "unreachable" },
    });
  });

  it("should give no status for a trusted or an unread certificate", () => {
    expect(Trust.statusOf(REACH, { state: "trusted" })).toBeUndefined();
    expect(Trust.statusOf(REACH)).toBeUndefined();
  });

  it("should ask for TLS when the record of a trusted Core has none", () => {
    expect(
      Trust.statusOf({ ...REACH, insecure: true }, { state: "trusted" }),
    ).toMatchObject({
      message: "The Core uses TLS",
      description: expect.stringMatching(/set its security to TLS/),
    });
  });
});
