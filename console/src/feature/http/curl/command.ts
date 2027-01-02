// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { http } from "@synnaxlabs/x";

/** A request that a curl command sends. */
export interface Command {
  method: http.Method;
  /** url always has a scheme. curl takes http when the command gives none. */
  url: string;
  /** headers hold each header that curl sends, except contentType. */
  headers: http.Header[];
  /** body is empty when the command sends none. */
  body: string;
  /**
   * contentType is the Content-Type that curl gives the body when no -H gives or
   * removes one, as for -d and --json. It is absent when curl gives none.
   */
  contentType?: string;
  /** user holds the credentials of -u, as user:password. */
  user?: string;
  /**
   * rest is the text from the first unquoted shell operator on, such as `| jq .`,
   * which the shell runs apart from curl. Absent when the command has none.
   */
  rest?: string;
}

/** A request to format as a curl command. */
export interface CrudeCommand {
  method?: http.Method;
  url: string;
  headers?: http.Header[];
  body?: string;
  /** contentType goes out as a Content-Type header when headers hold none. */
  contentType?: string;
  user?: string;
}

const ANSI_ESCAPES: Record<string, string> = {
  a: "\x07",
  b: "\b",
  e: "\x1b",
  E: "\x1b",
  f: "\f",
  n: "\n",
  r: "\r",
  t: "\t",
  v: "\v",
  "\\": "\\",
  "'": "'",
  '"': '"',
  "?": "?",
};

const HEX_ESCAPES: Record<string, number> = { x: 2, u: 4, U: 8 };

/** @returns the end of the $'...' string that starts at i, and its text. */
const readANSI = (command: string, start: number): [number, string] => {
  let text = "";
  let i = start;
  while (i < command.length) {
    const c = command.charAt(i);
    if (c === "'") return [i + 1, text];
    if (c !== "\\" || i + 1 >= command.length) {
      text += c;
      i++;
      continue;
    }
    const e = command.charAt(i + 1);
    const digits = HEX_ESCAPES[e];
    if (digits != null) {
      const hex = /^[0-9a-fA-F]+/.exec(command.slice(i + 2, i + 2 + digits))?.[0];
      if (hex != null) {
        text += String.fromCodePoint(parseInt(hex, 16));
        i += 2 + hex.length;
        continue;
      }
    }
    text += ANSI_ESCAPES[e] ?? `\\${e}`;
    i += 2;
  }
  throw new Error("The command has a quote that does not close.");
};

/** @returns the end of the "..." string that starts at i, and its text. */
const readDouble = (command: string, start: number): [number, string] => {
  let text = "";
  let i = start;
  while (i < command.length) {
    const c = command.charAt(i);
    if (c === '"') return [i + 1, text];
    const e = command.charAt(i + 1);
    if (c === "\\" && e === "\n") i += 2;
    else if (c === "\\" && e !== "" && '"\\$`'.includes(e)) {
      text += e;
      i += 2;
    } else {
      text += c;
      i++;
    }
  }
  throw new Error("The command has a quote that does not close.");
};

const OPERATORS = "|;&<>";

// A POSIX shell, cmd, and PowerShell join a line that ends in \, ^, and ` to the next.
const CONTINUATIONS = "\\^`";

/** @returns the index after the line end at i, or 0 if no line end is at i. */
const continuesLine = (command: string, i: number): number => {
  if (command.charAt(i) === "\n") return i + 1;
  if (command.startsWith("\r\n", i)) return i + 2;
  return 0;
};

/**
 * @returns whether the & at i joins the parts of a word, as in an unquoted URL query
 * (`?id=0&on=true`), and does not end the command.
 */
const joinsWord = (command: string, i: number, word: string | null): boolean => {
  const next = command.charAt(i + 1);
  return word != null && next !== "" && next !== "&" && !/\s/.test(next);
};

/**
 * Splits a command into words as a POSIX shell does, with no expansion. The words end
 * at the first unquoted operator, such as a pipe or a redirect, which starts another
 * command or sends the output elsewhere.
 * @returns the words, and the text from that operator on.
 */
const tokenize = (command: string): [string[], string] => {
  const words: string[] = [];
  let word: string | null = null;
  let i = 0;
  while (i < command.length) {
    const c = command.charAt(i);
    const next = command.charAt(i + 1);
    const lineEnd = continuesLine(command, i + 1);
    if (lineEnd > 0 && CONTINUATIONS.includes(c)) i = lineEnd;
    else if (c === "\\") {
      word = (word ?? "") + next;
      i += 2;
    } else if (c === "'") {
      const end = command.indexOf("'", i + 1);
      if (end < 0) throw new Error("The command has a quote that does not close.");
      word = (word ?? "") + command.slice(i + 1, end);
      i = end + 1;
    } else if (c === "$" && next === "'") {
      const [end, text] = readANSI(command, i + 2);
      word = (word ?? "") + text;
      i = end;
    } else if (c === '"') {
      const [end, text] = readDouble(command, i + 1);
      word = (word ?? "") + text;
      i = end;
    } else if (/\s/.test(c)) {
      if (word != null) words.push(word);
      word = null;
      i++;
    } else if (OPERATORS.includes(c) && !(c === "&" && joinsWord(command, i, word))) {
      // The digits before a redirect, as in 2>/dev/null, name a file descriptor.
      const redirect = (c === ">" || c === "<") && word != null && /^\d+$/.test(word);
      if (word != null && !redirect) words.push(word);
      const start = redirect && word != null ? i - word.length : i;
      return [words, command.slice(start).trim()];
    } else {
      word = (word ?? "") + c;
      i++;
    }
  }
  if (word != null) words.push(word);
  return [words, ""];
};

type ValueOption =
  | "request"
  | "header"
  | "data"
  | "data-raw"
  | "data-urlencode"
  | "json"
  | "user"
  | "url"
  | "user-agent"
  | "referer"
  | "cookie"
  | "ignored";

type FlagOption = "get" | "head" | "ignored";

const SHORT_VALUES: Record<string, ValueOption> = {
  X: "request",
  H: "header",
  d: "data",
  u: "user",
  A: "user-agent",
  e: "referer",
  b: "cookie",
  o: "ignored",
  m: "ignored",
  w: "ignored",
  E: "ignored",
};

const LONG_VALUES: Record<string, ValueOption> = {
  request: "request",
  header: "header",
  data: "data",
  "data-ascii": "data",
  "data-binary": "data",
  "data-raw": "data-raw",
  "data-urlencode": "data-urlencode",
  json: "json",
  user: "user",
  url: "url",
  "user-agent": "user-agent",
  referer: "referer",
  cookie: "cookie",
  output: "ignored",
  "max-time": "ignored",
  "connect-timeout": "ignored",
  "write-out": "ignored",
  retry: "ignored",
  cacert: "ignored",
  cert: "ignored",
  key: "ignored",
};

const SHORT_FLAGS: Record<string, FlagOption> = {
  G: "get",
  I: "head",
  s: "ignored",
  S: "ignored",
  k: "ignored",
  L: "ignored",
  v: "ignored",
  i: "ignored",
  f: "ignored",
  g: "ignored",
  N: "ignored",
};

const LONG_FLAGS: Record<string, FlagOption> = {
  get: "get",
  head: "head",
  silent: "ignored",
  "show-error": "ignored",
  insecure: "ignored",
  location: "ignored",
  verbose: "ignored",
  include: "ignored",
  fail: "ignored",
  compressed: "ignored",
  globoff: "ignored",
  "no-buffer": "ignored",
  "http1.1": "ignored",
  http2: "ignored",
};

const fromFile = (value: string): string => {
  if (value.startsWith("@"))
    throw new Error(`The command reads the body from the file \`${value.slice(1)}\`.`);
  return value;
};

// The forms are content, =content, name=content, @file, and name@file.
const urlEncoded = (value: string): string => {
  const eq = value.indexOf("=");
  const at = value.indexOf("@");
  if (at >= 0 && (eq < 0 || at < eq))
    throw new Error("The command reads the body from a file.");
  if (eq < 0) return encodeURIComponent(value);
  const name = value.slice(0, eq);
  const content = encodeURIComponent(value.slice(eq + 1));
  return name === "" ? content : `${name}=${content}`;
};

const isMethod = (value: string): value is http.Method =>
  (http.METHODS as readonly string[]).includes(value);

/** @returns whether word names the curl program, as `curl.exe` and `/bin/curl` do. */
export const isProgram = (word: string): boolean => /(^|\/)curl(\.exe)?$/i.test(word);

/**
 * Parses a curl command, as device docs give it, into the request that it sends. The
 * command can span lines joined by a backslash, a caret, or a backtick, and can quote
 * words as a POSIX shell does. The headers include those that curl adds, unless a -H
 * gives or removes them. The Content-Type that curl adds for the body is apart from
 * the headers, so a caller that drops the body can drop it too.
 * @throws {Error} if the command is not a curl command, has an option that it cannot
 * read, reads a file, or has no URL or more than one.
 */
export const parseCommand = (command: string): Command => {
  const [words, rest] = tokenize(command.trim());
  if (words[0] === "$") words.shift();
  const program = words.shift();
  if (program == null || !isProgram(program))
    throw new Error("The command does not start with curl.");
  let method: string | undefined;
  let head = false;
  let get = false;
  const urls: string[] = [];
  const headers: http.Header[] = [];
  // Names of the headers that -H gives or removes, in lower case.
  const given = new Set<string>();
  // Headers that options other than -H imply, by name in lower case. A -H wins.
  const implied = new Map<string, http.Header>();
  const imply = (name: string, value: string) =>
    implied.set(name.toLowerCase(), { name, value });
  let form = false;
  // The body that the data options send. Absent when the command gives none.
  let data: string | undefined;
  // curl joins the data of each option with &, but appends that of --json with none.
  const send = (value: string, separator = "&") => {
    data = data == null ? value : `${data}${separator}${value}`;
  };
  let user: string | undefined;
  const apply = (option: ValueOption, value: string) => {
    switch (option) {
      case "request":
        method = value.toUpperCase();
        break;
      case "header": {
        if (value.startsWith("@"))
          throw new Error(
            `The command reads headers from the file \`${value.slice(1)}\`.`,
          );
        const colon = value.indexOf(":");
        if (colon < 0) {
          if (!value.endsWith(";")) break;
          const name = value.slice(0, -1).trim();
          given.add(name.toLowerCase());
          headers.push({ name, value: "" });
          break;
        }
        const name = value.slice(0, colon).trim();
        const header = value.slice(colon + 1).trim();
        given.add(name.toLowerCase());
        // curl removes a header that the command gives with no value.
        if (header !== "") headers.push({ name, value: header });
        break;
      }
      case "data":
        send(fromFile(value));
        form = true;
        break;
      case "data-raw":
        send(value);
        form = true;
        break;
      case "data-urlencode":
        send(urlEncoded(value));
        form = true;
        break;
      case "json":
        send(fromFile(value), "");
        imply("Content-Type", "application/json");
        imply("Accept", "application/json");
        break;
      case "user":
        user = value;
        break;
      case "url":
        urls.push(value);
        break;
      case "user-agent":
        imply("User-Agent", value);
        break;
      case "referer":
        imply("Referer", value);
        break;
      case "cookie": {
        if (!value.includes("="))
          throw new Error(`The command reads cookies from the file \`${value}\`.`);
        const prev = implied.get("cookie")?.value;
        imply("Cookie", prev == null ? value : `${prev}; ${value}`);
        break;
      }
      case "ignored":
        break;
    }
  };
  const flag = (option: FlagOption) => {
    if (option === "get") get = true;
    if (option === "head") head = true;
  };
  const valueAfter = (i: number, name: string): string => {
    const value = words[i + 1];
    if (value == null) throw new Error(`The option \`${name}\` has no value.`);
    return value;
  };
  for (let i = 0; i < words.length; i++) {
    const word = words[i] ?? "";
    if (word.startsWith("--") && word.length > 2) {
      const name = word.slice(2);
      const valueOption = LONG_VALUES[name];
      const flagOption = LONG_FLAGS[name];
      if (valueOption != null) {
        apply(valueOption, valueAfter(i, word));
        i++;
      } else if (flagOption != null) flag(flagOption);
      else
        throw new Error(
          `The command has the option \`${word}\`, which is not supported.`,
        );
      continue;
    }
    if (word.startsWith("-") && word.length > 1) {
      for (let j = 1; j < word.length; j++) {
        const c = word.charAt(j);
        const valueOption = SHORT_VALUES[c];
        if (valueOption != null) {
          const rest = word.slice(j + 1);
          if (rest !== "") apply(valueOption, rest);
          else {
            apply(valueOption, valueAfter(i, `-${c}`));
            i++;
          }
          break;
        }
        const flagOption = SHORT_FLAGS[c];
        if (flagOption == null)
          throw new Error(
            `The command has the option \`-${c}\`, which is not supported.`,
          );
        flag(flagOption);
      }
      continue;
    }
    urls.push(word);
  }
  const [target] = urls;
  if (target == null) throw new Error("The command has no URL.");
  if (urls.length > 1) throw new Error("The command has more than one URL.");
  let url = /^[a-zA-Z][a-zA-Z0-9+.-]*:\/\//.test(target) ? target : `http://${target}`;
  let body = data ?? "";
  let contentType = implied.get("content-type")?.value;
  implied.delete("content-type");
  if (get && body !== "") {
    url += `${url.includes("?") ? "&" : "?"}${body}`;
    body = "";
  } else if (form) contentType ??= "application/x-www-form-urlencoded";
  if (given.has("content-type")) contentType = undefined;
  for (const [name, header] of implied) if (!given.has(name)) headers.push(header);
  // curl sends POST when the command gives any data option, even an empty one.
  if (method == null)
    if (head) method = "HEAD";
    else method = get || data == null ? "GET" : "POST";

  if (!isMethod(method))
    throw new Error(`The command sends the method ${method}, which is not supported.`);
  return {
    method,
    url,
    headers,
    body,
    ...(contentType == null ? {} : { contentType }),
    ...(user == null ? {} : { user }),
    ...(rest === "" ? {} : { rest }),
  };
};

const quote = (word: string): string =>
  /^[\w@%+=:,./-]+$/.test(word) ? word : `'${word.replaceAll("'", `'\\''`)}'`;

/**
 * @returns a curl command that sends the request, one option to a line. A POSIX shell
 * runs it.
 */
export const formatCommand = ({
  method = "GET",
  url,
  headers: given = [],
  body = "",
  contentType,
  user,
}: CrudeCommand): string => {
  const typed = given.some((h) => h.name.toLowerCase() === "content-type");
  const headers =
    contentType == null || typed
      ? given
      : [...given, { name: "Content-Type", value: contentType }];
  const first = ["curl"];
  if (method === "HEAD") first.push("--head");
  else if (method !== "GET" || body !== "") first.push("-X", method);
  first.push(quote(url));
  const lines = [first.join(" ")];
  for (const { name, value } of headers)
    lines.push(`-H ${quote(value.trim() === "" ? `${name};` : `${name}: ${value}`)}`);
  // Without this, curl gives a body the form Content-Type.
  if (body !== "" && !headers.some((h) => h.name.toLowerCase() === "content-type"))
    lines.push("-H Content-Type:");
  if (user != null) lines.push(`-u ${quote(user)}`);
  if (body !== "") lines.push(`--data-raw ${quote(body)}`);
  return lines.join(" \\\n  ");
};
