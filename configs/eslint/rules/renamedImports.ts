// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Rule, Scope } from "eslint";

const IDENTIFIER = /^[A-Za-z_$][\w$]*$/;

// Names that an import may give but a declaration may not, so their import needs an
// alias.
const RESERVED = new Set([
  "break",
  "case",
  "catch",
  "class",
  "const",
  "continue",
  "debugger",
  "default",
  "delete",
  "do",
  "else",
  "enum",
  "export",
  "extends",
  "false",
  "finally",
  "for",
  "function",
  "if",
  "import",
  "in",
  "instanceof",
  "new",
  "null",
  "return",
  "super",
  "switch",
  "this",
  "throw",
  "true",
  "try",
  "typeof",
  "var",
  "void",
  "while",
  "with",
  "yield",
  "await",
  "let",
  "static",
  "implements",
  "interface",
  "package",
  "private",
  "protected",
  "public",
]);

const boundNames = (scopes: Scope.Scope[]): Set<string> => {
  const names = new Set<string>();
  for (const scope of scopes) {
    // A configured global has no declaration. It counts only when the code reads it.
    for (const variable of scope.variables)
      if (variable.defs.length > 0) names.add(variable.name);
    for (const ref of scope.through) names.add(ref.identifier.name);
  }
  return names;
};

// Renames each reference to the alias. A shorthand property and a bare export keep the
// name that other code sees. A property keyed by the imported name becomes shorthand.
const fix =
  (
    sourceCode: Rule.RuleContext["sourceCode"],
    node: Rule.Node,
    name: string,
    variable: Scope.Variable,
  ): Rule.ReportFixer =>
  (fixer) => {
    const local = variable.name;
    const prefix = sourceCode.getText(node).startsWith("type ") ? "type " : "";
    const fixes = [fixer.replaceText(node, `${prefix}${name}`)];
    for (const ref of variable.references) {
      const id = ref.identifier as Rule.Node;
      const parent = id.parent;
      if (parent?.type === "Property" && parent.shorthand)
        fixes.push(fixer.replaceText(parent, `${local}: ${name}`));
      else if (
        parent?.type === "Property" &&
        parent.value === id &&
        !parent.computed &&
        parent.key.type === "Identifier" &&
        parent.key.name === name
      )
        fixes.push(fixer.replaceText(parent, name));
      else if (
        parent?.type === "ExportSpecifier" &&
        parent.local === id &&
        sourceCode.getText(parent.exported) === local
      )
        fixes.push(fixer.replaceText(parent, `${name} as ${local}`));
      else fixes.push(fixer.replaceText(id, name));
    }
    return fixes;
  };

export const renamedImports: Rule.RuleModule = {
  meta: {
    type: "suggestion",
    fixable: "code",
    docs: { description: "Allow an import alias only for a name collision." },
    messages: {
      alias:
        "Import {{name}} without an alias: no other {{name}} is bound in this file. An alias only resolves a name collision.",
    },
    schema: [],
  },
  create: (context) => {
    const specifiers: Array<{
      node: Rule.Node;
      name: string;
      variable: Scope.Variable | undefined;
    }> = [];
    return {
      ImportSpecifier: (node) => {
        const { imported, local } = node;
        const name =
          imported.type === "Identifier" ? imported.name : String(imported.value);
        // A leading _ marks an import that the file keeps without reading it.
        if (
          name === local.name ||
          local.name.startsWith("_") ||
          RESERVED.has(name) ||
          !IDENTIFIER.test(name)
        )
          return;
        const [variable] = context.sourceCode.getDeclaredVariables(node);
        specifiers.push({ node, name, variable });
      },
      "Program:exit": () => {
        if (specifiers.length === 0) return;
        const bound = boundNames(context.sourceCode.scopeManager.scopes);
        for (const { node, name, variable } of specifiers)
          if (!bound.has(name))
            context.report({
              node,
              messageId: "alias",
              data: { name },
              fix:
                variable == null ? null : fix(context.sourceCode, node, name, variable),
            });
      },
    };
  },
};
