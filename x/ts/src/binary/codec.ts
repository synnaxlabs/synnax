// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { z } from "zod";

import { encodeBase64 } from "@/binary/base64";
import { caseconv } from "@/caseconv";
import { zod } from "@/zod";

/** Codec is an entity that encodes and decodes messages to and from a binary format. */
export interface Codec {
  /** The HTTP content type of the encoder */
  contentType: string;

  /**
   * Encodes the given payload into a binary representation.
   * @returns An ArrayBuffer containing the encoded payload.
   */
  encode: (payload: unknown, schema?: z.ZodType) => Uint8Array<ArrayBuffer>;

  /**
   * Decodes the given binary representation into a type checked payload.
   * @param opts - Options forwarded to schema parsing, e.g. a label naming the value in
   * parse error messages.
   */
  decode: <P extends z.ZodType>(
    data: Uint8Array | ArrayBuffer,
    schema?: P,
    opts?: zod.ParseOptions,
  ) => z.infer<P>;
}

/**
 * Stringifies a value as JSON with its keys unchanged. Where JSON has no form for a
 * value, it writes bytes as base64, other typed arrays as arrays, and bigints and
 * non-finite numbers as text. An undefined value is null.
 */
export const stringifyJSON = (value: unknown): string =>
  JSON.stringify(
    value ?? null,
    function (this: Record<string, unknown>, key: string, v) {
      // A Node Buffer's toJSON runs before the replacer, so read the raw value.
      const raw = this[key];
      if (raw instanceof Uint8Array) return encodeBase64(raw);
      if (raw instanceof DataView)
        return encodeBase64(new Uint8Array(raw.buffer, raw.byteOffset, raw.byteLength));
      if (ArrayBuffer.isView(v)) return Array.from(v as Uint8Array);
      if (typeof v === "bigint") return v.toString();
      // JSON has no non-finite number, so send the text that a float decodes.
      if (typeof v === "number" && !Number.isFinite(v)) return String(v);
      return v;
    },
  );

/** JSONCodec is a JSON implementation of Codec. */
export class JSONCodec implements Codec {
  contentType = "application/json";
  private readonly decoder: TextDecoder;
  private readonly encoder: TextEncoder;

  constructor() {
    this.decoder = new TextDecoder();
    this.encoder = new TextEncoder();
  }

  encode(payload: unknown, schema?: z.ZodType): Uint8Array<ArrayBuffer> {
    return this.encoder.encode(this.encodeString(payload, schema));
  }

  decode<P extends z.ZodType>(
    data: Uint8Array | ArrayBuffer,
    schema?: P,
    opts?: zod.ParseOptions,
  ): z.infer<P> {
    return this.decodeString(this.decoder.decode(data), schema, opts);
  }

  decodeString<P extends z.ZodType>(
    data: string,
    schema?: P,
    opts?: zod.ParseOptions,
  ): z.infer<P> {
    const parsed = JSON.parse(data);
    const unpacked = caseconv.snakeToCamel(parsed, { schema });
    return schema != null
      ? zod.parse(schema, unpacked, opts)
      : (unpacked as z.infer<P>);
  }

  encodeString(payload: unknown, schema?: z.ZodType): string {
    const parsed = schema != null ? zod.parse(schema, payload) : payload;
    return stringifyJSON(caseconv.camelToSnake(parsed ?? {}, { schema }));
  }
}

export class TextCodec implements Codec {
  contentType = "text/plain";

  encode(payload: unknown): Uint8Array<ArrayBuffer> {
    if (typeof payload !== "string")
      throw new Error("TextCodec.encode payload must be a string");
    return new TextEncoder().encode(payload);
  }

  decode<P extends z.ZodType>(
    data: Uint8Array | ArrayBuffer,
    schema?: P,
    opts?: zod.ParseOptions,
  ): z.infer<P> {
    const text = new TextDecoder().decode(data);
    return schema != null
      ? zod.parse(schema, text, { label: opts?.label ?? "text data" })
      : (text as z.infer<P>);
  }
}

export const JSON_CODEC = new JSONCodec();
export const TEXT_CODEC = new TextCodec();
