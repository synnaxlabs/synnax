// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Runs the grammar specs in this folder. A spec starts with a
// `// SYNTAX TEST "<scope>" "<name>"` line. Each `//   ^^^ scope - other` line checks
// the columns under its carets on the last source line: every token there must hold
// the scopes before the `-` in order, and none of the scopes after it.

import { readdirSync, readFileSync } from "node:fs";
import { createRequire } from "node:module";
import { dirname, join, relative } from "node:path";
import { fileURLToPath } from "node:url";

import oniguruma from "vscode-oniguruma";
import textmate from "vscode-textmate";

const require = createRequire(import.meta.url);
const dir = dirname(fileURLToPath(import.meta.url));
const grammarPath = join(dir, "..", "syntaxes", "oracle.tmLanguage.json");
const grammarSource = readFileSync(grammarPath, "utf8");
const scopeName: string = JSON.parse(grammarSource).scopeName;

await oniguruma.loadWASM(
  readFileSync(require.resolve("vscode-oniguruma/release/onig.wasm")),
);
const registry = new textmate.Registry({
  onigLib: Promise.resolve({
    createOnigScanner: (patterns) => new oniguruma.OnigScanner(patterns),
    createOnigString: (s) => new oniguruma.OnigString(s),
  }),
  loadGrammar: async (scope) =>
    scope === scopeName ? textmate.parseRawGrammar(grammarSource, grammarPath) : null,
});
const grammar = await registry.loadGrammar(scopeName);
if (grammar == null) throw new Error(`cannot load grammar ${scopeName}`);

const HEADER = /^\/\/ SYNTAX TEST "([^"]+)"/;
const ASSERTION = /^(\s*\/\/\s*)(\^+)(.*)$/;
const UNSUPPORTED = /^\s*\/\/\s*<-/;

const subsequence = (scopes: string[], wanted: string[]): boolean => {
  let i = 0;
  for (const s of scopes) if (i < wanted.length && s === wanted[i]) i++;
  return i === wanted.length;
};

const runFile = (path: string): { checks: number; failures: string[] } => {
  const lines = readFileSync(path, "utf8").split(/\r?\n/);
  const name = relative(process.cwd(), path);
  const header = HEADER.exec(lines[0]);
  if (header == null) throw new Error(`${name}:1: missing SYNTAX TEST header`);
  if (header[1] !== scopeName)
    throw new Error(`${name}:1: unknown scope ${header[1]}, want ${scopeName}`);
  const failures: string[] = [];
  let checks = 0;
  let stack = textmate.INITIAL;
  let tokens: textmate.IToken[] = [];
  let source = 0;
  for (const [i, line] of lines.entries()) {
    if (UNSUPPORTED.test(line))
      throw new Error(`${name}:${i + 1}: <- is not supported`);
    const assertion = ASSERTION.exec(line);
    if (assertion == null) {
      ({ tokens, ruleStack: stack } = grammar.tokenizeLine(line, stack));
      source = i;
      continue;
    }
    const [, prefix, carets, rest] = assertion;
    const [want, exclude = ""] = rest.split(" - ");
    const required = want.trim().split(/\s+/).filter(Boolean);
    const excluded = exclude.trim().split(/\s+/).filter(Boolean);
    checks++;
    const from = prefix.length;
    const to = from + carets.length;
    const at = `${name}:${i + 1}`;
    if (required.length === 0 && excluded.length === 0)
      failures.push(`${at}: assertion names no scopes`);
    if (to > lines[source].length)
      failures.push(`${at}: carets end past the end of line ${source + 1}`);
    let covered = 0;
    for (const token of tokens) {
      if (token.endIndex <= from || token.startIndex >= to) continue;
      covered++;
      const missing = !subsequence(token.scopes, required);
      const present = excluded.filter((s) => token.scopes.includes(s));
      if (!missing && present.length === 0) continue;
      const text = lines[source].slice(token.startIndex, token.endIndex);
      const pos = `${name}:${source + 1}:${token.startIndex + 1}`;
      let msg = `${pos}: "${text}" has scopes [${token.scopes.join(" ")}]`;
      if (missing) msg += `, want [${required.join(" ")}] in order`;
      if (present.length > 0) msg += `, must not have [${present.join(" ")}]`;
      failures.push(msg);
    }
    if (covered === 0) failures.push(`${at}: no tokens under the carets`);
  }
  return { checks, failures };
};

let checks = 0;
const failures: string[] = [];
const files = readdirSync(dir)
  .filter((f) => f.endsWith(".oracle"))
  .sort();
if (files.length === 0) throw new Error(`no .oracle specs in ${dir}`);
for (const file of files) {
  const result = runFile(join(dir, file));
  checks += result.checks;
  failures.push(...result.failures);
}
for (const f of failures) console.error(`FAIL ${f}`);
console.log(`${files.length} files, ${checks} assertions, ${failures.length} failures`);
if (failures.length > 0) process.exit(1);
