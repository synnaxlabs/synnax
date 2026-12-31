// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { scheduler } from "@/scheduler";

// The size in bytes of the text that one step parses.
const STEP = 64 * 1024;

const QUOTE = 34;
const COMMA = 44;
const COLON = 58;
const BACKSLASH = 92;
const OPEN_ARRAY = 91;
const CLOSE_ARRAY = 93;
const OPEN_OBJECT = 123;
const CLOSE_OBJECT = 125;

const isSpace = (byte: number | undefined): boolean =>
  byte === 32 || byte === 10 || byte === 13 || byte === 9;

// Returns the index after the string that opens at start.
const skipString = (bytes: Uint8Array, start: number): number => {
  for (let i = start + 1; i < bytes.length; i++)
    if (bytes[i] === BACKSLASH) i++;
    else if (bytes[i] === QUOTE) return i + 1;
  return bytes.length;
};

/**
 * Parses UTF-8 JSON as JSON.parse does, and pauses between the parts of a large value.
 * A string is one part, whatever its size.
 * @param slicer - Decides when to pause.
 * @throws {SyntaxError} if the bytes are not valid JSON.
 */
export const parseSliced = async (
  bytes: Uint8Array,
  slicer: scheduler.Slicer,
): Promise<unknown> => {
  const decoder = new TextDecoder();
  const parse = (start: number, end: number, open = "", close = ""): unknown =>
    JSON.parse(open + decoder.decode(bytes.subarray(start, end)) + close);

  const isBlank = (start: number, end: number): boolean => {
    for (let i = start; i < end; i++) if (!isSpace(bytes[i])) return false;
    return true;
  };

  const parseValue = async (from: number, to: number): Promise<unknown> => {
    let start = from;
    let end = to;
    while (start < end && isSpace(bytes[start])) start++;
    while (end > start && isSpace(bytes[end - 1])) end--;
    const first = bytes[start];
    const isArray = first === OPEN_ARRAY;
    if (end - start <= STEP || (!isArray && first !== OPEN_OBJECT))
      return parse(start, end);
    if (bytes[end - 1] !== (isArray ? CLOSE_ARRAY : CLOSE_OBJECT))
      return parse(start, end);

    const list: unknown[] = [];
    const record: Record<string, unknown> = {};
    const setField = (key: string, value: unknown): void => {
      if (key !== "__proto__") record[key] = value;
      // JSON.parse makes "__proto__" an own field, and an assignment does not.
      else
        Object.defineProperty(record, key, {
          value,
          configurable: true,
          enumerable: true,
          writable: true,
        });
    };
    // Parses the small members in [groupStart, groupEnd) in one step.
    const parseGroup = (groupStart: number, groupEnd: number): void => {
      if (isArray) {
        for (const value of parse(groupStart, groupEnd, "[", "]") as unknown[])
          list.push(value);
        return;
      }
      const group = parse(groupStart, groupEnd, "{", "}") as Record<string, unknown>;
      for (const key of Object.keys(group)) setField(key, group[key]);
    };

    let groupStart = start + 1;
    let memberStart = groupStart;
    let colon = -1;
    let depth = 0;
    let nextPause = start + STEP;
    let closed = false;
    const last = end - 1;
    for (let i = groupStart; i <= last; i++) {
      if (i >= nextPause) {
        // The scan of a large member takes time too.
        const paused = slicer.pause();
        if (paused != null) await paused;
        nextPause = i + STEP;
      }
      const byte = bytes[i];
      if (byte === QUOTE) {
        i = skipString(bytes, i) - 1;
        continue;
      }
      if (i < last) {
        if (byte === OPEN_ARRAY || byte === OPEN_OBJECT) depth++;
        else if (byte === CLOSE_ARRAY || byte === CLOSE_OBJECT) depth--;
        else if (byte === COLON && depth === 0 && colon === -1) colon = i;
        if (byte !== COMMA || depth !== 0) continue;
      } else if (isBlank(memberStart, i)) {
        // A comma before the close is not valid.
        if (memberStart > start + 1) break;
        return isArray ? [] : {};
      }
      // A member ends here.
      if (i - memberStart > STEP) {
        if (memberStart > groupStart) {
          if (isBlank(groupStart, memberStart - 1)) break;
          parseGroup(groupStart, memberStart - 1);
        }
        if (isArray) list.push(await parseValue(memberStart, i));
        else {
          const key = colon === -1 ? undefined : parse(memberStart, colon);
          if (typeof key !== "string") break;
          setField(key, await parseValue(colon + 1, i));
        }
        groupStart = i + 1;
        nextPause = i;
      } else if (i - groupStart > STEP || i === last) {
        parseGroup(groupStart, i);
        groupStart = i + 1;
        nextPause = i;
      }
      closed = i === last && depth === 0;
      memberStart = i + 1;
      colon = -1;
    }
    // The value is not valid, so this throws the error of JSON.parse.
    if (!closed) return parse(start, end);
    return isArray ? list : record;
  };
  return await parseValue(0, bytes.length);
};
