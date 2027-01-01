// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { RuleTester } from "eslint";
import globals from "globals";
import tseslint from "typescript-eslint";
import { describe, it } from "vitest";

import { renamedImports } from "./renamedImports";

RuleTester.describe = describe;
RuleTester.it = it;
RuleTester.itOnly = it.only;

const tester = new RuleTester({
  languageOptions: {
    parser: tseslint.parser,
    parserOptions: { ecmaFeatures: { jsx: true } },
    globals: globals.browser,
  },
});

tester.run("renamed-imports", renamedImports, {
  valid: [
    'import { Tree } from "a";\nexport const t = Tree;',
    'import { Tree as Base } from "a";\nexport const Tree = Base;',
    'import { Tree as Base } from "a";\nexport interface Tree extends Base {}',
    'import { Form } from "a";\nimport { Form as PForm } from "b";\nexport const f = [Form, PForm];',
    'import { Device as PlatformDevice } from "a";\nconst f = (Device: number) => [Device, PlatformDevice];\nexport { f };',
    'import { Event as XEvent } from "a";\nexport const e = [XEvent, Event];',
    'import { Range as XRange } from "a";\nexport type R = [XRange, Range];',
    'import { default as main } from "a";\nexport const m = main;',
    'import { delete as del } from "a";\nexport const d = del;',
    'import { "a-b" as ab } from "a";\nexport const x = ab;',
    'export { Tree as Base } from "a";',
    'import { type resource as _resource } from "a";\nexport const r = 1;',
    'import * as Base from "a";\nexport const b = Base;',
    'import Base from "a";\nexport const b = Base;',
  ],
  invalid: [
    {
      code: 'import { Synnax as Client } from "a";\nexport const c = new Client();',
      output: 'import { Synnax } from "a";\nexport const c = new Synnax();',
      errors: [{ messageId: "alias", data: { name: "Synnax" } }],
    },
    {
      code: 'import { Node as XNode } from "a";\nexport const n = [XNode];',
      output: 'import { Node } from "a";\nexport const n = [Node];',
      errors: [{ messageId: "alias", data: { name: "Node" } }],
    },
    {
      code: 'import { type Props as BaseProps } from "a";\nexport type P = BaseProps;',
      output: 'import { type Props } from "a";\nexport type P = Props;',
      errors: [{ messageId: "alias" }],
    },
    {
      code: 'import type { Props as BaseProps } from "a";\nexport type P = BaseProps;',
      output: 'import type { Props } from "a";\nexport type P = Props;',
      errors: [{ messageId: "alias" }],
    },
    {
      code: 'import { v4 as uuid } from "a";\nexport const o = { uuid };',
      output: 'import { v4 } from "a";\nexport const o = { uuid: v4 };',
      errors: [{ messageId: "alias" }],
    },
    {
      code: 'import { v4 as uuid } from "a";\nexport { uuid };',
      output: 'import { v4 } from "a";\nexport { v4 as uuid };',
      errors: [{ messageId: "alias" }],
    },
    {
      code: 'import { v4 as uuid } from "a";\nexport { uuid as id };',
      output: 'import { v4 } from "a";\nexport { v4 as id };',
      errors: [{ messageId: "alias" }],
    },
    {
      code: 'import { Menu as PMenu } from "a";\nexport const m = <PMenu.Item><PMenu /></PMenu.Item>;',
      output:
        'import { Menu } from "a";\nexport const m = <Menu.Item><Menu /></Menu.Item>;',
      errors: [{ messageId: "alias" }],
    },
    {
      code: 'import { Menu as PMenu } from "a";\nexport const m = <PMenu>x</PMenu>;',
      output: 'import { Menu } from "a";\nexport const m = <Menu>x</Menu>;',
      errors: [{ messageId: "alias" }],
    },
    {
      code: 'import { Device as PDevice } from "a";\nexport const o = { Device: PDevice };',
      output: 'import { Device } from "a";\nexport const o = { Device };',
      errors: [{ messageId: "alias" }],
    },
    {
      code: 'import { foo as _foo } from "a";\nexport const f = _foo;',
      output: 'import { foo } from "a";\nexport const f = foo;',
      errors: [{ messageId: "alias" }],
    },
    {
      code: 'import { a as b, c as d } from "a";\nexport const x = [b, d];',
      // ESLint applies the second fix in its next pass.
      output: 'import { a, c as d } from "a";\nexport const x = [a, d];',
      errors: [{ messageId: "alias" }, { messageId: "alias" }],
    },
  ],
});
