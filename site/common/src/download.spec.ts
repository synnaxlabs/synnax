// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { CDN } from "./cdn";
import { retryDownloads } from "./download";

const URL = `${CDN}/landing/images/spacex.png`;

const setup = (...results: (() => Response)[]) => {
  const fetcher = vi.fn<typeof fetch>();
  for (const result of results) fetcher.mockImplementationOnce(async () => result());
  const warn = vi.fn();
  const download = retryDownloads({ fetch: fetcher, warn });
  return { download, fetcher, warn };
};

const lost = (): Response => {
  throw new TypeError("fetch failed");
};
const cut = () =>
  new Response(
    new ReadableStream({
      start: (controller) => controller.error(new TypeError("terminated")),
    }),
  );
const status = (code: number) => () => new Response(null, { status: code });
const found = () => new Response("image", { headers: { Etag: "abc" } });

describe("retryDownloads", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  it.each([
    ["the connection fails", lost, "fetch failed"],
    ["the body stops partway", cut, "terminated"],
    ["the CDN returns a 5xx status", status(503), "status 503"],
  ])("should download the file again when %s once", async (_, failure, message) => {
    const { download, fetcher, warn } = setup(failure, found);
    const downloaded = download(new Request(URL));
    await vi.runAllTimersAsync();
    const response = await downloaded;
    expect(await response.text()).toBe("image");
    expect(response.headers.get("Etag")).toBe("abc");
    expect(fetcher).toHaveBeenCalledTimes(2);
    expect(warn).toHaveBeenCalledExactlyOnceWith(expect.stringContaining(message));
  });

  it("should throw the last error when every try fails", async () => {
    const { download, fetcher } = setup(lost, lost, lost, lost);
    const failed = expect(download(URL)).rejects.toThrow("fetch failed");
    await vi.advanceTimersByTimeAsync(7000);
    await failed;
    expect(fetcher).toHaveBeenCalledTimes(4);
  });

  it("should return the last response when every try gets a 5xx status", async () => {
    const { download, fetcher } = setup(
      status(503),
      status(503),
      status(503),
      status(502),
    );
    const downloaded = download(URL);
    await vi.runAllTimersAsync();
    expect((await downloaded).status).toBe(502);
    expect(fetcher).toHaveBeenCalledTimes(4);
  });

  it.each([404, 304])("should return a %i at once", async (code) => {
    const { download, fetcher } = setup(status(code));
    expect((await download(URL)).status).toBe(code);
    expect(fetcher).toHaveBeenCalledOnce();
  });

  it("should not retry a request to another origin", async () => {
    const { download, fetcher } = setup(lost);
    await expect(download("https://example.com/a.png")).rejects.toThrow("fetch failed");
    expect(fetcher).toHaveBeenCalledOnce();
  });
});
