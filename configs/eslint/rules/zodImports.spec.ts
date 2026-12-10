// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { RuleTester } from "eslint";
import tseslint from "typescript-eslint";
import { describe, it } from "vitest";

import { zodImports } from "./zodImports";

RuleTester.describe = describe;
RuleTester.it = it;
RuleTester.itOnly = it.only;

const tester = new RuleTester({ languageOptions: { parser: tseslint.parser } });

tester.run("zod-imports", zodImports, {
  valid: [
    'import * as z from "zod";\nexport const s = z.string();',
    'import type { z } from "zod";\nexport type P = z.core.ParsePayload;',
    'import { ZodError } from "zod";\nexport const e = ZodError;',
    'import { util } from "zod/v4/core";\nexport const a = util.aborted;',
    "const z = { core: 1 };\nexport const c = z.core;",
    'import * as z from "zod";\nexport interface D extends z.core.$ZodTypeDef {}',
    'import * as z from "zod";\nexport class C implements z.core.$ZodType {}',
    'import type { ZodType } from "zod";\nexport type T = ZodType;',
  ],
  invalid: [
    {
      code: 'import { z } from "zod";',
      output: 'import * as z from "zod";',
      errors: [{ messageId: "namespace" }],
    },
    {
      code: 'import type * as z from "zod";',
      output: 'import type { z } from "zod";',
      errors: [{ messageId: "type" }],
    },
    {
      code: 'import type z from "zod";',
      output: 'import type { z } from "zod";',
      errors: [{ messageId: "type" }],
    },
    {
      code: 'import z from "zod";',
      output: 'import * as z from "zod";',
      errors: [{ messageId: "namespace" }],
    },
    {
      code: 'import { ZodError, z } from "zod";',
      output: null,
      errors: [{ messageId: "namespace" }],
    },
    {
      code: 'import * as z from "zod";\nexport const a = z.core.util.aborted;',
      output: null,
      errors: [{ messageId: "core" }],
    },
    {
      code: 'import * as z from "zod";\nexport const a = z.core.util as object;',
      output: null,
      errors: [{ messageId: "core" }],
    },
  ],
});
