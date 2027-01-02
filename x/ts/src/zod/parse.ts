// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { z } from "zod";

import { errors } from "@/errors";
import { primitive } from "@/primitive";
import { atKeys } from "@/zod/atKeys";
import { type FormatOptions, formatPath, formatValue } from "@/zod/fmt";
import { redact } from "@/zod/sensitive";

const DEFAULT_LABEL = "value";
const PARSE_ERROR_TYPE = "zod.parse";
const MARKER = "✗";
const MAX_ALIGN_WIDTH = 60;

export interface ParseOptions {
  label?: string;
  context?: Record<string, unknown>;
}

// Tight limits for sibling context values rendered inline in a parent view. The
// faithful version of the input lives on `err.input` and in `toStatus().details.input`
// for callers that need the full structure.
const PARENT_VIEW_OPTIONS = {
  maxStringLength: 60,
  maxArrayLength: 3,
  maxDepth: 3,
} satisfies FormatOptions;

const parentPath = (path: ReadonlyArray<PropertyKey>): ReadonlyArray<PropertyKey> =>
  path.slice(0, -1);

/**
 * Returns a concise "expected X" phrase for a single zod issue. This is the core
 * description used everywhere: in the margin-annotated parent view as the reason text,
 * and as a prefix for the flat root-level form that appends `, received Y`. The
 * `received` value is intentionally NOT part of this phrase; callers that need to show
 * it append it separately depending on whether they have a local value or the root
 * itself is the failing one.
 */
const describeCore = (issue: z.core.$ZodIssue): string => {
  switch (issue.code) {
    case "invalid_type":
      return `expected ${issue.expected}`;
    case "invalid_value":
      return `expected one of ${JSON.stringify(issue.values)}`;
    case "unrecognized_keys":
      return "unexpected key";
    case "too_small": {
      const op = issue.inclusive === false ? ">" : ">=";
      return `${issue.origin} too small: expected ${op}${issue.minimum}`;
    }
    case "too_big": {
      const op = issue.inclusive === false ? "<" : "<=";
      return `${issue.origin} too large: expected ${op}${issue.maximum}`;
    }
    case "invalid_format":
      return `expected ${issue.format} format`;
    case "not_multiple_of":
      return `expected multiple of ${issue.divisor}`;
    case "custom":
      return issue.message || "custom validation failed";
    default:
      return issue.message;
  }
};

/**
 * A "expected X, received Y" phrase for root-level issues where the whole input is
 * the failing value. Only reached for path-less issues since `expandUnrecognizedKeys`
 * pushes any `unrecognized_keys` issues into the parent-view path before this runs.
 */
const describeFlat = (issue: z.core.$ZodIssue, root: unknown): string => {
  const received = JSON.stringify(formatValue(root));
  return `${describeCore(issue)}, received ${received}`;
};

/**
 * Returns the maximum path depth reached by any issue within a list, recursing into
 * nested invalid_union / invalid_key / invalid_element branches. Used to pick the
 * union branch that got furthest before failing, which is usually the variant the
 * caller actually intended.
 */
const branchDepth = (issues: ReadonlyArray<z.core.$ZodIssue>): number => {
  let max = 0;
  for (const issue of issues) {
    if (issue.path.length > max) max = issue.path.length;
    if (issue.code === "invalid_union" && "errors" in issue)
      for (const branch of issue.errors) {
        const d = branchDepth(branch);
        if (d > max) max = d;
      }
    if (
      (issue.code === "invalid_key" || issue.code === "invalid_element") &&
      "issues" in issue
    ) {
      const d = branchDepth(issue.issues);
      if (d > max) max = d;
    }
  }
  return max;
};

/**
 * Walks a list of zod issues and expands every nested-issue container into its
 * leaves, with the outer path prepended:
 *
 * - `invalid_union` → picks the deepest-reaching branch and flattens it
 * - `invalid_element` → flattens nested issues, prepending the failing element's
 *   key as a path segment (so errors point at `record[badKey]` directly)
 * - `invalid_key` → flattens nested issues at the outer path, since the "bad key"
 *   has no distinct position in the input
 *
 * The result is a flat list of leaf issues pointing at specific locations in the
 * input.
 */
const flattenIssues = (
  issues: ReadonlyArray<z.core.$ZodIssue>,
  basePath: ReadonlyArray<PropertyKey> = [],
): z.core.$ZodIssue[] => {
  const out: z.core.$ZodIssue[] = [];
  for (const issue of issues) {
    const fullPath = [...basePath, ...issue.path];
    if (issue.code === "invalid_union" && "errors" in issue) {
      let best: z.core.$ZodIssue[] | undefined;
      let bestDepth = 0;
      for (const branch of issue.errors) {
        const d = branchDepth(branch);
        if (best != null && d <= bestDepth) continue;
        best = branch;
        bestDepth = d;
      }
      if (best != null) {
        out.push(...flattenIssues(best, fullPath));
        continue;
      }
    }
    if (
      issue.code === "invalid_element" &&
      "issues" in issue &&
      "key" in issue &&
      (typeof issue.key === "string" || typeof issue.key === "number")
    ) {
      out.push(...flattenIssues(issue.issues, [...fullPath, issue.key]));
      continue;
    }
    if (issue.code === "invalid_key" && "issues" in issue) {
      out.push(...flattenIssues(issue.issues, fullPath));
      continue;
    }
    out.push({ ...issue, path: fullPath });
  }
  return out;
};

/**
 * Expands unrecognized_keys issues into per-key issues so each bad key becomes its
 * own mark in the parent view. After expansion each synthesized issue points at a
 * single offending key via its path.
 */
const expandUnrecognizedKeys = (
  issues: ReadonlyArray<z.core.$ZodIssue>,
): z.core.$ZodIssue[] => {
  const out: z.core.$ZodIssue[] = [];
  for (const issue of issues) {
    if (
      issue.code === "unrecognized_keys" &&
      "keys" in issue &&
      Array.isArray(issue.keys)
    ) {
      for (const key of issue.keys) out.push({ ...issue, path: [...issue.path, key] });
      continue;
    }
    out.push(issue);
  }
  return out;
};

interface Mark {
  reason: string;
  missing: boolean;
}

/**
 * Renders an object or array with margin markers (`✗`) on the keys that have issues,
 * annotating each bad key with the expected type. Synthetic `<missing>` entries are
 * appended for keys the schema expected but the input didn't contain. `baseIndent` is
 * the column at which the opening brace sits. Marked lines place the marker two columns
 * to the left of where the key's quote begins so that content still aligns with
 * unmarked lines. For array parents, the truncation window is extended to include any
 * marked index so that the reader can always see the annotated element.
 */
const renderParentView = (
  parent: unknown,
  marks: Map<string, Mark>,
  baseIndent: string,
): string[] => {
  const inner = `${baseIndent}  `;
  const marked = `${baseIndent + MARKER} `;
  let options: FormatOptions = PARENT_VIEW_OPTIONS;

  // For array parents, ensure the truncation window includes all marked indices
  // so the ✗ lines aren't silently dropped when a bad entry lies past the
  // effective maxArrayLength.
  if (Array.isArray(parent)) {
    let maxIdx = -1;
    for (const key of marks.keys()) {
      const idx = Number(key);
      if (Number.isInteger(idx) && idx > maxIdx) maxIdx = idx;
    }
    if (maxIdx >= PARENT_VIEW_OPTIONS.maxArrayLength)
      options = { ...options, maxArrayLength: maxIdx + 2 };
  }

  // Pass the parent through formatValue so depth / array / string truncation is
  // applied consistently to the rendered siblings.
  const sanitized = formatValue(parent, options);

  // The parent is not a container only when the union flattener picks a branch whose
  // parent path is not in the input. Show the bad value and the first reason on one
  // marker line.
  if (sanitized == null || typeof sanitized !== "object") {
    const val = JSON.stringify(sanitized);
    const first = marks.values().next().value;
    const reason = first ? `  × ${first.reason}` : "";
    return [`${marked}${val}${reason}`];
  }

  const lines: string[] = [];
  const isArray = Array.isArray(sanitized);
  lines.push(`${baseIndent}${isArray ? "[" : "{"}`);

  interface Entry {
    content: string;
    mark?: Mark;
  }

  const entries: Entry[] = [];

  if (isArray) {
    const arr = sanitized as unknown[];
    for (let i = 0; i < arr.length; i++) {
      const mark = marks.get(String(i));
      entries.push({
        content: JSON.stringify(arr[i]),
        mark: mark && !mark.missing ? mark : undefined,
      });
    }
  } else {
    const obj = sanitized as Record<string, unknown>;
    for (const k of Object.keys(obj)) {
      const mark = marks.get(k);
      entries.push({
        content: `"${k}": ${JSON.stringify(obj[k])}`,
        mark: mark && !mark.missing ? mark : undefined,
      });
    }
    // Synthetic missing entries for fields the schema expected but the input lacks.
    for (const [k, mark] of marks.entries())
      if (mark.missing)
        entries.push({
          content: `"${k}": <missing>`,
          mark,
        });
  }

  // Compute alignment width for the reasons, capped so that one abnormally long
  // marked line doesn't push the column way to the right.
  let alignWidth = 0;
  for (const [i, e] of entries.entries()) {
    if (e.mark == null) continue;
    const trailing = i < entries.length - 1 ? 1 : 0;
    const w = e.content.length + trailing;
    if (w > alignWidth && w <= MAX_ALIGN_WIDTH) alignWidth = w;
  }

  for (const [i, e] of entries.entries()) {
    const comma = i < entries.length - 1 ? "," : "";
    const line = e.content + comma;
    if (e.mark != null) {
      const pad = " ".repeat(Math.max(2, alignWidth - line.length + 2));
      lines.push(`${marked}${line}${pad}× ${e.mark.reason}`);
    } else lines.push(`${inner}${line}`);
  }

  lines.push(baseIndent + (isArray ? "]" : "}"));
  return lines;
};

const ROOT_GROUP = "__root__";

// formatPath writes ["a.b"] and ["a", "b"] as the same text, so it cannot key a group.
const groupKey = (path: ReadonlyArray<PropertyKey>): string =>
  JSON.stringify(path.map((p) => (typeof p === "symbol" ? String(p) : p)));

const renderIssues = (
  issues: ReadonlyArray<z.core.$ZodIssue>,
  root: unknown,
): string => {
  // Group issues by parent path. Map iteration order is insertion order, which
  // preserves zod's traversal order without a parallel index array.
  const groups = new Map<string, z.core.$ZodIssue[]>();
  for (const issue of issues) {
    const key = issue.path.length === 0 ? ROOT_GROUP : groupKey(parentPath(issue.path));
    const existing = groups.get(key);
    if (existing != null) existing.push(issue);
    else groups.set(key, [issue]);
  }

  const blocks: string[] = [];
  for (const [key, group] of groups) {
    // Root-level issues (path.length === 0): flat bullets, no parent view.
    if (key === ROOT_GROUP) {
      blocks.push(group.map((i) => `  × ${describeFlat(i, root)}`).join("\n"));
      continue;
    }

    // Every group holds the issue that created it.
    const parentArr = parentPath(group[0]!.path);
    const { present, value: parent } = atKeys(root, parentArr);

    // The union flattener can pick a branch whose parent is not in the input. Show a
    // flat at/× block for it.
    if (!present) {
      blocks.push(
        group
          .map((i) => `  at ${formatPath(i.path)}\n    × ${describeFlat(i, root)}`)
          .join("\n"),
      );
      continue;
    }

    // Build a marks map keyed by the last path segment so renderParentView can
    // annotate each bad key in place.
    const marks = new Map<string, Mark>();
    for (const issue of group) {
      const lastKey = String(issue.path.at(-1));
      const found = atKeys(root, issue.path);
      const reason = describeCore(issue);
      const prev = marks.get(lastKey);
      marks.set(lastKey, {
        reason: prev == null ? reason : `${prev.reason}; ${reason}`,
        missing: !found.present,
      });
    }

    const isRootParent = parentArr.length === 0;
    const baseIndent = isRootParent ? "  " : "    ";
    const viewLines = renderParentView(parent, marks, baseIndent);
    if (isRootParent) blocks.push(viewLines.join("\n"));
    else blocks.push([`  at ${formatPath(parentArr)}`, ...viewLines].join("\n"));
  }

  return blocks.join("\n\n");
};

const formatContextLine = (context: Record<string, unknown>): string => {
  const entries = Object.entries(context);
  if (entries.every(([, v]) => primitive.is(v)))
    return entries
      .map(([k, v]) => `${k}=${typeof v === "string" ? v : String(v)}`)
      .join(", ");
  return JSON.stringify(formatValue(context), null, 2);
};

interface FormatParams {
  issues: ReadonlyArray<z.core.$ZodIssue>;
  input: unknown;
  label: string;
  context?: Record<string, unknown>;
}

const format = ({ issues, input, label, context }: FormatParams): string => {
  const flat = expandUnrecognizedKeys(flattenIssues(issues));
  const count = flat.length === 1 ? "1 issue" : `${flat.length} issues`;
  const parts: string[] = [`Failed to parse ${label} (${count})`];
  parts.push(renderIssues(flat, input));
  if (context != null && Object.keys(context).length > 0)
    parts.push(`  context: ${formatContextLine(context)}`);
  return parts.join("\n\n");
};

export interface ParseErrorParams {
  issues: ReadonlyArray<z.core.$ZodIssue>;
  input: unknown;
  label: string;
  context?: Record<string, unknown>;
  cause?: unknown;
}

/**
 * The error that `zod.parse` throws when a value fails to parse. It keeps the input, a
 * label, and optional context, so the status system can show a richer message than a
 * raw `ZodError`. Match it with `ParseError.matches(err)`, not `instanceof`, which
 * fails across workers and network hops. The `(N issues)` count in `err.message` can
 * differ from `err.issues.length`: the message counts leaves after union, element, and
 * unrecognized-key expansion, while `err.issues` holds the zod array unchanged.
 */
export class ParseError extends errors.createTyped(PARSE_ERROR_TYPE) {
  readonly issues: ReadonlyArray<z.core.$ZodIssue>;
  readonly input: unknown;
  readonly label: string;
  readonly context?: Record<string, unknown>;

  constructor({ issues, input, label, context, cause }: ParseErrorParams) {
    super(format({ issues, input, label, context }), { cause });
    this.issues = issues;
    this.input = input;
    this.label = label;
    this.context = context;
  }

  toStatus() {
    const details: Record<string, unknown> = {
      input: formatValue(this.input),
      issues: this.issues,
    };
    if (this.context != null) details.context = this.context;
    return {
      message: `Failed to parse ${this.label}`,
      description: this.message,
      details,
    };
  }
}

interface ParseErrorPayload {
  label: string;
  context?: Record<string, unknown>;
  issues: ReadonlyArray<unknown>;
  input: unknown;
}

errors.register({
  encode: (err) => {
    if (!ParseError.matches(err)) return null;
    const pe = err as ParseError;
    const payload: ParseErrorPayload = {
      label: pe.label,
      context: pe.context,
      issues: pe.issues,
      input: formatValue(pe.input),
    };
    const data = JSON.stringify(payload, (_, v) =>
      typeof v === "bigint" ? v.toString() : v,
    );
    return { type: PARSE_ERROR_TYPE, data };
  },
  decode: (payload) => {
    if (payload.type !== PARSE_ERROR_TYPE) return null;
    const parsed = JSON.parse(payload.data) as ParseErrorPayload;
    return new ParseError({
      issues: parsed.issues as ReadonlyArray<z.core.$ZodIssue>,
      input: parsed.input,
      label: parsed.label,
      context: parsed.context,
    });
  },
});

/**
 * Parses `value` against `schema`. On failure, throws a `ParseError` that retains the
 * original input along with a human-readable label and optional context fields. A value
 * that a `sensitive` schema checks is redacted in that input. The error's `message` is
 * a pre-formatted breakdown suitable for logs and status display.
 */
export const parse = <S extends z.ZodType>(
  schema: S,
  value: unknown,
  options: ParseOptions = {},
): z.infer<S> => {
  const result = schema.safeParse(value);
  if (result.success) return result.data;
  throw new ParseError({
    issues: result.error.issues,
    input: redact(schema, value),
    label: options.label ?? DEFAULT_LABEL,
    context: options.context,
    cause: result.error,
  });
};
