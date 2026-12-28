// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Zip, ZipDeflate, ZipPassThrough } from "fflate";

import { errors } from "@/errors";

/** A source file: a path relative to the archive root in forward-slash form, read
 * lazily. */
export interface Source {
  path: string;
  /** Reads the file's contents. */
  read: () => Promise<Uint8Array<ArrayBuffer> | Blob>;
}

/** Options for {@link create}. */
export interface CreateOptions {
  /** Whether to compress each file. */
  compressed?: boolean;
}

// The first time that a zip can hold. It is a local time, since fflate writes one.
const MODIFIED = new Date(1980, 0, 1);

const toBytes = async (
  data: Uint8Array<ArrayBuffer> | Blob,
): Promise<Uint8Array<ArrayBuffer>> =>
  data instanceof Uint8Array ? data : new Uint8Array(await data.arrayBuffer());

/**
 * Zips the source files into a byte stream. Files are read one at a time into a
 * streaming zip, so peak memory holds one file's bytes beside the chunks the consumer
 * has not drained. A source whose read fails errors the stream. No entry holds the time
 * of the call, so equal files in the same order give equal bytes.
 */
export const create = (
  files: Source[],
  { compressed = false }: CreateOptions = {},
): ReadableStream<Uint8Array> =>
  new ReadableStream({
    start(controller) {
      const zip = new Zip((err, chunk, final) => {
        if (err != null) return controller.error(err);
        controller.enqueue(chunk);
        if (final) controller.close();
      });
      const write = async (): Promise<void> => {
        for (const file of files) {
          const entry = compressed
            ? new ZipDeflate(file.path)
            : new ZipPassThrough(file.path);
          entry.mtime = MODIFIED;
          zip.add(entry);
          entry.push(await toBytes(await file.read()), true);
        }
        zip.end();
      };
      write().catch((err: unknown) => controller.error(errors.fromUnknown(err)));
    },
  });
