// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { z } from "zod";

import { narrow } from "@/narrow";
import { record } from "@/record";
import { zod } from "@/zod";

/** Marks Zod schemas whose keys must not be converted. */
const PRESERVE_CASE_SYMBOL = "synnax.caseconv.preserveCase";

/**
 * Marks Zod record schemas whose keys are semantic values but whose values are
 * ordinary typed payloads: the keys stay untouched, the values still convert.
 */
const PRESERVE_KEYS_SYMBOL = "synnax.caseconv.preserveKeys";

/** Holds the function that camelToSnake writes a schema's values through. */
const ENCODE_SYMBOL = "synnax.caseconv.encode";

type Encoder = (value: never) => unknown;

interface ZodDef extends z.core.$ZodTypeDef {
  innerType?: z.core.SomeType;
  valueType?: z.core.SomeType;
  options?: readonly z.core.SomeType[];
  in?: z.core.SomeType;
  out?: z.core.SomeType;
  element?: z.core.SomeType;
  getter?: () => z.core.SomeType;
  shape?: Record<string, z.ZodType>;
  discriminator?: string;
}

interface ZodInternals extends z.core.$ZodTypeInternals {
  def: ZodDef;
}

interface ZodSchema extends z.core.$ZodType {
  [PRESERVE_CASE_SYMBOL]?: boolean;
  [PRESERVE_KEYS_SYMBOL]?: boolean;
  [ENCODE_SYMBOL]?: Encoder;
  _zod: ZodInternals;
  shape?: Record<string, z.ZodType>;
  sourceType?: () => { shape?: Record<string, z.ZodType> } | undefined;
}

/**
 * Marks a Zod schema so its keys and nested content skip case conversion. Use it where
 * keys are semantic values (OPC UA NodeIds, Modbus channel keys) rather than property
 * names.
 *
 * @example
 * const propertiesZ = z.object({
 *   read: z.object({
 *     channels: preserveCase(z.record(z.string(), z.number()))
 *   })
 * });
 */
export const preserveCase = <T extends z.ZodType>(schema: T): T => {
  (schema as ZodSchema)[PRESERVE_CASE_SYMBOL] = true;
  return schema;
};

/**
 * Marks a Zod record schema so its keys skip case conversion while the keys of its
 * values still convert. Use it for maps keyed by semantic identifiers (element keys,
 * channel names) whose values are ordinary typed payloads.
 */
export const preserveKeys = <T extends z.ZodType>(schema: T): T => {
  (schema as ZodSchema)[PRESERVE_KEYS_SYMBOL] = true;
  return schema;
};

/**
 * Marks a Zod schema so camelToSnake writes each array value it parses through encode,
 * as a color tuple is written as a hex string. snakeToCamel and snakeToCamelPath parse
 * the encoded value back through the schema, which must accept the encoded form. The
 * mark carries through optional, nullable, and default wrappers, and through the input
 * of a pipe, such as the one that zod.nullToUndefined builds.
 */
export const encodeWith = <T extends z.ZodType>(
  schema: T,
  encode: (value: z.output<T>) => unknown,
): T => {
  (schema as unknown as ZodSchema)[ENCODE_SYMBOL] = encode;
  return schema;
};

const getEncoder = (
  schema: z.ZodType | z.core.SomeType | undefined,
): ((value: unknown) => unknown) | undefined => {
  if (schema == null) return undefined;
  const s = schema as ZodSchema;
  const encode = s[ENCODE_SYMBOL];
  if (encode != null) return encode as (value: unknown) => unknown;
  const def = s._zod.def;
  if (def.innerType != null) return getEncoder(def.innerType);
  return def.type === "pipe" ? getEncoder(def.in) : undefined;
};

const hasPreserveKeysMarker = (schema: unknown): boolean =>
  schema != null && typeof schema === "object" && PRESERVE_KEYS_SYMBOL in schema;

/**
 * Extracts the value schema from a Zod record schema, traversing wrappers (optional,
 * nullable, default, pipe) and unions to find the inner record.
 */
const getRecordValueSchema = (
  schema: z.ZodType | z.core.SomeType | undefined,
): z.ZodType | undefined => {
  if (schema == null) return undefined;
  const def = (schema as ZodSchema)._zod.def;
  if (def.type === "record" && def.valueType != null) return def.valueType as z.ZodType;
  if (def.type === "lazy" && def.getter != null)
    return getRecordValueSchema(def.getter());
  if (def.innerType != null) return getRecordValueSchema(def.innerType);
  if (def.in != null) return getRecordValueSchema(def.in);
  if (Array.isArray(def.options))
    for (const option of def.options) {
      const result = getRecordValueSchema(option);
      if (result != null) return result;
    }
  return undefined;
};

/**
 * @returns true if the schema, or any schema it wraps (optional, nullable, union,
 * transform), carries the preserve-case marker.
 */
const hasPreserveCaseMarker = (
  schema: z.ZodType | z.core.SomeType | undefined,
): boolean => {
  if (schema == null) return false;

  if (PRESERVE_CASE_SYMBOL in schema) return true;

  const def = (schema as ZodSchema)._zod.def;

  if (def.innerType && hasPreserveCaseMarker(def.innerType)) return true;

  if (def.type === "union" && Array.isArray(def.options))
    return def.options.some(hasPreserveCaseMarker);

  if (def.type === "pipe")
    return hasPreserveCaseMarker(def.in) || hasPreserveCaseMarker(def.out);

  return false;
};

/**
 * @returns the element schema of an array, looking through wrappers and unions, or
 * undefined when the schema is not an array.
 */
const getArrayElementSchema = (
  schema: z.ZodType | z.core.SomeType | undefined,
): z.ZodType | undefined => {
  if (schema == null) return undefined;
  const def = (schema as ZodSchema)._zod.def;
  if (def.type === "array" && def.element != null) return def.element as z.ZodType;
  if (def.type === "lazy" && def.getter != null)
    return getArrayElementSchema(def.getter());
  if (def.innerType != null) return getArrayElementSchema(def.innerType);
  if (def.type === "union" && Array.isArray(def.options))
    for (const option of def.options) {
      const result = getArrayElementSchema(option);
      if (result != null) return result;
    }

  return undefined;
};

/**
 * @returns the option of a discriminated union that the discriminator of data selects,
 * or undefined when data selects no option.
 */
const selectOption = (def: ZodDef, data: unknown): z.core.SomeType | undefined => {
  const key = def.discriminator;
  if (key == null || def.options == null || !narrow.isObject(data)) return undefined;
  const value = data[key] ?? data[camelToSnakeStr(key)];
  if (
    typeof value !== "string" &&
    typeof value !== "number" &&
    typeof value !== "boolean"
  )
    return undefined;
  return def.options.find((o) => o._zod.propValues?.[key]?.has(value));
};

/**
 * @returns the shape (field name to ZodType) of an object schema, looking through
 * wrappers, or null for non-object schemas. A discriminated union gives the shape of
 * the option that data selects. Other union options are merged with earlier options
 * winning key conflicts, so a lookup of one field name resolves to the variant that
 * declares it.
 */
const getSchemaShape = (
  schema: z.ZodType | z.core.SomeType | undefined,
  data?: unknown,
): Record<string, z.ZodType> | null => {
  if (schema == null) return null;
  const s = schema as ZodSchema;
  if (s.shape != null) return s.shape;
  if (typeof s.sourceType === "function") {
    const st = s.sourceType();
    if (st?.shape != null) return st.shape;
  }
  const def = s._zod.def;
  if (def.type === "lazy" && def.getter != null)
    return getSchemaShape(def.getter(), data);
  if (def.innerType != null) return getSchemaShape(def.innerType, data);
  if (def.type === "union" && Array.isArray(def.options)) {
    const selected = selectOption(def, data);
    if (selected != null) return getSchemaShape(selected, data);
    let merged: Record<string, z.ZodType> | null = null;
    for (const option of def.options) {
      const result = getSchemaShape(option);
      if (result == null) continue;
      if (merged == null) merged = { ...result };
      else
        for (const [k, v] of Object.entries(result)) if (!(k in merged)) merged[k] = v;
    }
    return merged;
  }

  if (def.type === "pipe")
    return getSchemaShape(def.in, data) ?? getSchemaShape(def.out, data);
  return null;
};

/** @returns the schema of the field that a shape declares as key or as alt. */
const getField = (
  shape: Record<string, z.ZodType>,
  key: string,
  alt: string,
): z.ZodType | undefined => {
  if (Object.hasOwn(shape, key)) return shape[key];
  if (Object.hasOwn(shape, alt)) return shape[alt];
  return undefined;
};

// A final id or ids word stays an acronym: node_id becomes nodeID, not nodeId.
const SNAKE_WORD = /(?!^)_ids?$|_[a-z]/g;

const capitalizeWord = (m: string): string => {
  if (m.length === 2) return m.charAt(1).toUpperCase();
  return m === "_id" ? "ID" : "IDs";
};

const snakeToCamelStr = (str: string): string => {
  if (str.length === 0) return str;
  const hasUnderscore = str.indexOf("_") !== -1;
  const c = hasUnderscore ? str.replace(SNAKE_WORD, capitalizeWord) : str;
  const first = c.charCodeAt(0);
  if (first < 65 || first > 90) return c; // not uppercase A-Z
  if (c.length > 1 && c.charCodeAt(1) >= 65 && c.charCodeAt(1) <= 90) return c;
  return String.fromCharCode(first + 32) + c.slice(1);
};

// decodeMarked parses a value read off the wire, which holds its encoded form, back
// through its marked schema. A strict decode throws a zod.ParseError for a value the
// schema rejects. Otherwise the value stays as it is, for the caller's own parse to
// reject with its label and path.
const decodeMarked = (schema: z.ZodType, value: unknown, strict: boolean): unknown => {
  if (strict) return zod.parse(schema, value);
  const result = schema.safeParse(value);
  return result.success ? result.data : value;
};

const createConverter = (
  f: (v: string) => string,
  encodes: boolean = false,
  strict: boolean = false,
): (<V>(obj: V, opt?: Options) => V) => {
  const encoderOf = (schema: z.ZodType | undefined) =>
    encodes ? getEncoder(schema) : undefined;
  const decoderOf = (
    schema: z.ZodType | undefined,
  ): ((value: unknown) => unknown) | undefined =>
    encodes || schema == null || getEncoder(schema) == null
      ? undefined
      : (value) => decodeMarked(schema, value, strict);
  const mapArray = (arr: unknown[], elemOpt: Options): unknown[] => {
    const encode = encoderOf(elemOpt.schema);
    const decode = decoderOf(elemOpt.schema);
    return arr.map((v) => {
      if (decode != null && (typeof v === "string" || Array.isArray(v)))
        return decode(v);
      if (isValidObject(v)) {
        if (!isPreservedType(v)) return converter(v, elemOpt);
      } else if (Array.isArray(v)) {
        if (encode != null) return encode(v);
        return mapArray(v, { schema: getArrayElementSchema(elemOpt.schema) });
      }
      return v;
    });
  };
  const converter = <V>(obj: V, opt: Options = {}): V => {
    if (Array.isArray(obj)) {
      const encode = encoderOf(opt.schema);
      if (encode != null) return encode(obj) as V;
      const decode = decoderOf(opt.schema);
      if (decode != null) return decode(obj) as V;
      const elemOpt: Options = { schema: getArrayElementSchema(opt.schema) };
      return obj.map((v) => converter(v, elemOpt)) as V;
    }
    if (!isValidObject(obj) || isPreservedType(obj)) return obj;

    if (opt.schema != null && hasPreserveCaseMarker(opt.schema)) return obj;

    if (opt.schema != null && hasPreserveKeysMarker(opt.schema)) {
      const valueSchema = getRecordValueSchema(opt.schema);
      const childOpt: Options = { schema: valueSchema };
      const res: record.Unknown = {};
      const anyObj = obj as record.Unknown;
      const decode = decoderOf(valueSchema);
      for (const key of Object.keys(anyObj)) {
        let value = anyObj[key];
        if (decode != null && (typeof value === "string" || Array.isArray(value)))
          value = decode(value);
        else if (isValidObject(value)) {
          if (!isPreservedType(value)) value = converter(value, childOpt);
        } else if (Array.isArray(value)) {
          const encode = encoderOf(valueSchema);
          if (encode != null) value = encode(value);
          else
            value = mapArray(value as unknown[], {
              schema: getArrayElementSchema(valueSchema),
            });
        }
        res[key] = value;
      }
      return res as V;
    }

    const schema = opt.schema;
    const res: record.Unknown = {};
    const anyObj = obj as record.Unknown;
    if ("toJSON" in anyObj && typeof anyObj.toJSON === "function")
      return converter(anyObj.toJSON(), opt);

    const shape = getSchemaShape(schema, obj);
    // A record has no shape, so its values convert through its value schema.
    const valueSchema = shape == null ? getRecordValueSchema(schema) : undefined;
    const childOpt: Options = { schema: undefined };
    for (const key of Object.keys(anyObj)) {
      let value = anyObj[key];
      const nkey = f(key);

      // The schema keys are camelCase, so key matches in camelToSnake and nkey matches
      // in snakeToCamel.
      const propSchema: z.ZodType | undefined =
        shape != null ? getField(shape, key, nkey) : valueSchema;
      const decode = decoderOf(propSchema);

      if (decode != null && (typeof value === "string" || Array.isArray(value)))
        value = decode(value);
      else if (isValidObject(value)) {
        if (!isPreservedType(value)) {
          childOpt.schema = propSchema;
          value = converter(value, childOpt);
        }
      } else if (Array.isArray(value)) {
        const encode = encoderOf(propSchema);
        if (encode != null) value = encode(value);
        else {
          childOpt.schema = getArrayElementSchema(propSchema);
          value = mapArray(value as unknown[], childOpt);
        }
      }

      res[nkey] = value;
    }

    return res as V;
  };
  return converter;
};

/**
 * Converts the keys of the given value from snake_case to camelCase. Only snake_case
 * converts: a key like "foo-bar" stays as it is. A final id or ids word becomes ID or
 * IDs, so node_id gives nodeID. String values stay as they are; use
 * {@link snakeToCamelKey} to convert a string.
 */
export const snakeToCamel = createConverter(snakeToCamelStr);

/** Converts a snake_case key to camelCase, the way {@link snakeToCamel} does. */
export const snakeToCamelKey = snakeToCamelStr;

const UPPER_A = "A".charCodeAt(0);
const UPPER_I = "I".charCodeAt(0);
const UPPER_Z = "Z".charCodeAt(0);
const LOWER_A = "a".charCodeAt(0);
const LOWER_Z = "z".charCodeAt(0);
const DIGIT_0 = "0".charCodeAt(0);
const DIGIT_9 = "9".charCodeAt(0);
const UPPER_TO_LOWER = LOWER_A - UPPER_A;

// camelToSnakeStr inverts snakeToCamel. The first word break is always a capital
// following a lowercase or digit, so the prefix scan finds it without allocating
// (an already-snake string is returned as-is). From there a capital breaks a word
// if it follows a lowercase/digit or continues an uppercase run entered from one,
// so fooXY (from foo_x_y) splits fully while a leading run like NS=1;ID=5 stays put. A
// final ID or IDs is one word, so nodeID gives node_id and not node_i_d.
const camelToSnakeStr = (str: string): string => {
  const n = str.length;
  let i = 1;
  for (; i < n; i++) {
    const c = str.charCodeAt(i);
    if (c < UPPER_A || c > UPPER_Z) continue;
    const prev = str.charCodeAt(i - 1);
    if ((prev >= LOWER_A && prev <= LOWER_Z) || (prev >= DIGIT_0 && prev <= DIGIT_9))
      break;
  }
  if (i >= n) return str;
  let res = str.slice(0, i);
  // enteredFromLower stays true across an uppercase run begun after a lowercase or
  // digit, so every capital in fooXY splits rather than just the first.
  let enteredFromLower = true;
  for (; i < n; i++) {
    const c = str.charCodeAt(i);
    if (c < UPPER_A || c > UPPER_Z) {
      enteredFromLower = false;
      res += str[i];
      continue;
    }
    const prev = str.charCodeAt(i - 1);
    if ((prev >= LOWER_A && prev <= LOWER_Z) || (prev >= DIGIT_0 && prev <= DIGIT_9))
      enteredFromLower = true;
    else if (prev < UPPER_A || prev > UPPER_Z) enteredFromLower = false;
    if (enteredFromLower && c === UPPER_I) {
      if (i === n - 2 && str.endsWith("ID")) return `${res}_id`;
      if (i === n - 3 && str.endsWith("IDs")) return `${res}_ids`;
    }
    res += enteredFromLower ? `_${String.fromCharCode(c + UPPER_TO_LOWER)}` : str[i];
  }
  return res;
};

/**
 * Converts the keys of the given value from camelCase to snake_case. A final ID or IDs
 * is one word, so nodeID gives node_id. String values stay as they are; use
 * {@link camelToSnakeKey} to convert a string.
 */
export const camelToSnake = createConverter(camelToSnakeStr, true);

/** Converts a camelCase key to snake_case, the way {@link camelToSnake} does. */
export const camelToSnakeKey = camelToSnakeStr;

/** The value of a union's discriminator, at the path that ends at the discriminator. */
export interface Discriminator {
  path: string[];
  value: unknown;
}

/** Options for {@link snakeToCamelPath} and {@link camelToSnakePath}. */
export interface PathOptions {
  /** The schema that the document converts with. */
  schema?: z.ZodType;
  /** The document that the path goes into. A segment into a list is an entry key. */
  data?: unknown;
  /**
   * Values that select the option of a union ahead of data. Each path is in the case of
   * the input path, not the converted one.
   */
  discriminators?: Discriminator[];
}

// selector returns an object that holds the discriminator of the union at path.
const selector = (
  discriminators: Discriminator[] | undefined,
  path: string[],
): record.Unknown | undefined => {
  const found = discriminators?.find(
    (d) =>
      d.path.length === path.length + 1 && path.every((seg, i) => d.path[i] === seg),
  );
  const key = found?.path[path.length];
  return found == null || key == null ? undefined : { [key]: found.value };
};

/** A path converted the way the converter of the same direction converts keys. */
export interface ConvertedPath {
  path: string[];
  /**
   * Converts a value at the end of the path the way the document converts it.
   * @throws {zod.ParseError} from snakeToCamelPath, if a schema marked with encodeWith
   * rejects a value inside it. A null value of an optional marked schema passes
   * through.
   */
  convert: <V>(value: V) => V;
}

type Converter = ReturnType<typeof createConverter>;

const createPathConverter =
  (f: (v: string) => string, converter: Converter, encodes: boolean = false) =>
  (
    path: string[],
    { schema, data, discriminators }: PathOptions = {},
  ): ConvertedPath => {
    const out: string[] = [];
    const src: string[] = [];
    let s = schema;
    let d = data;
    let preserved = false;
    for (const seg of path) {
      if (!preserved && hasPreserveCaseMarker(s)) preserved = true;
      if (preserved) {
        out.push(seg);
        continue;
      }
      if (Array.isArray(d) || (d == null && getArrayElementSchema(s) != null)) {
        out.push(seg);
        s = getArrayElementSchema(s);
        d = Array.isArray(d) ? d[record.indexOfKey(d, seg)] : undefined;
        src.push(seg);
        continue;
      }
      const keysKept = hasPreserveKeysMarker(s);
      const next = keysKept ? seg : f(seg);
      out.push(next);
      if (keysKept) s = getRecordValueSchema(s);
      else {
        const shape = getSchemaShape(s, selector(discriminators, src) ?? d);
        s = shape != null ? getField(shape, seg, next) : getRecordValueSchema(s);
      }
      const obj = narrow.isObject(d) ? d : undefined;
      d = obj?.[seg] ?? obj?.[next];
      src.push(seg);
    }
    const convert = <V>(value: V): V =>
      preserved ? value : convertChild(value, s, converter, encodes);
    return { path: out, convert };
  };

// convertChild converts a field value the way the object branch of a converter does.
const convertChild = <V>(
  value: V,
  schema: z.ZodType | undefined,
  converter: Converter,
  encodes: boolean,
): V => {
  if (
    !encodes &&
    schema != null &&
    getEncoder(schema) != null &&
    !(value == null && schema.safeParse(undefined).success)
  )
    return decodeMarked(schema, value, true) as V;
  if (isValidObject(value))
    return isPreservedType(value) ? value : converter(value, { schema });
  if (!Array.isArray(value)) return value;
  const encode = encodes ? getEncoder(schema) : undefined;
  if (encode != null) return encode(value) as V;
  const element = getArrayElementSchema(schema);
  return value.map((v: unknown) => convertChild(v, element, converter, encodes)) as V;
};

/**
 * Converts a snake_case path into a document the way {@link snakeToCamel} converts the
 * keys of the whole document with the same schema. A segment into a list, into a record
 * with preserved keys, or under a preserved-case schema stays as it is. Nothing parses
 * the converted value after it, so its convert throws a zod.ParseError when a schema
 * marked with encodeWith rejects a value inside it. A null value of an optional marked
 * schema passes through.
 */
export const snakeToCamelPath = createPathConverter(
  snakeToCamelStr,
  createConverter(snakeToCamelStr, false, true),
);

/**
 * Converts a camelCase path into a document the way {@link camelToSnake} converts the
 * keys of the whole document with the same schema.
 */
export const camelToSnakePath = createPathConverter(
  camelToSnakeStr,
  camelToSnake,
  true,
);

export interface Options {
  /** The schema that the value converts with. */
  schema?: z.ZodType;
}

const isValidObject = (obj: unknown): boolean =>
  obj != null && typeof obj === "object" && !Array.isArray(obj);

const isPreservedType = (obj: unknown): boolean =>
  ArrayBuffer.isView(obj) || obj instanceof Number || obj instanceof String;
