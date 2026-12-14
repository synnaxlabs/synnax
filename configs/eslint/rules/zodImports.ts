// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Rule } from "eslint";

// The Zod entries whose z namespace the rule checks.
const ZOD_SOURCES = new Set(["zod"]);

// TypeScript nodes that hold a value, unlike the others, which hold only types.
const VALUE_TS_NODES = new Set([
  "TSAsExpression",
  "TSInstantiationExpression",
  "TSNonNullExpression",
  "TSSatisfiesExpression",
]);

const inType = (node: Rule.Node): boolean => {
  for (let n: Rule.Node | null = node.parent; n != null; n = n.parent)
    if (n.type.startsWith("TS") && !VALUE_TS_NODES.has(n.type)) return true;
  return false;
};

// A bundler keeps all of Zod for a named or default value import of z, and for a read
// of z.core at run time. A namespace import lets it drop what the code does not use. A
// type-only import names z, because TypeScript 7 loses the types of a type-only
// namespace import of Zod in a declaration file that another package reads.
export const zodImports: Rule.RuleModule = {
  meta: {
    type: "problem",
    fixable: "code",
    docs: { description: "Require a namespace value import of Zod." },
    messages: {
      namespace: 'Import Zod as `import * as {{name}} from "{{source}}"`.',
      type: 'Import Zod\'s types as `import type { z } from "{{source}}"`.',
      core: 'Import Zod\'s core from "zod/v4/core", not {{name}}.core.',
    },
    schema: [],
  },
  create: (context) => {
    const namespaces = new Set<string>();
    return {
      ImportDeclaration: (node) => {
        const source = node.source.value;
        if (typeof source !== "string" || !ZOD_SOURCES.has(source)) return;
        const typeOnly = "importKind" in node && node.importKind === "type";
        const { specifiers } = node;
        const fix = (text: string): Rule.ReportFixer | null =>
          specifiers.length === 1 ? (fixer) => fixer.replaceText(node, text) : null;
        for (const spec of specifiers) {
          if (spec.type === "ImportSpecifier") {
            const { imported } = spec;
            const name =
              imported.type === "Identifier" ? imported.name : imported.value;
            if (name !== "z" || typeOnly) continue;
          }
          const { name } = spec.local;
          if (!typeOnly) {
            if (spec.type === "ImportNamespaceSpecifier") {
              namespaces.add(name);
              continue;
            }
            context.report({
              node: spec,
              messageId: "namespace",
              data: { name, source },
              fix: fix(`import * as ${name} from "${source}";`),
            });
            continue;
          }
          context.report({
            node: spec,
            messageId: "type",
            data: { source },
            fix: name === "z" ? fix(`import type { z } from "${source}";`) : null,
          });
        }
      },
      MemberExpression: (node) => {
        if (
          node.object.type === "Identifier" &&
          namespaces.has(node.object.name) &&
          !node.computed &&
          node.property.type === "Identifier" &&
          node.property.name === "core" &&
          !inType(node)
        )
          context.report({ node, messageId: "core", data: { name: node.object.name } });
      },
    };
  },
};
