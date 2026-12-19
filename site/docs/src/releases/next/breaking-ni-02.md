---
section: breaking
topic: NI
---

- The built-in cold-junction source of an NI thermocouple channel is `builtin`, not
  `built_in`. The update converts stored tasks. Change `"built_in"` to `"builtin"` in
  your scripts. Python, TypeScript, and C++: `BuiltInCJC` is `BuiltinCJC`. In Python,
  `ni.BuiltInCJC` is a deprecated alias of `ni.BuiltinCJC` that v0.64 removes.
  TypeScript: `builtInCJCZ` is `builtinCJCZ`.
