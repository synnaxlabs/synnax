---
section: breaking
topic: Client type names
---

- Initialisms in generated client type names are now upper case. Python, TypeScript, and
  C++: `CanIdentifier` is `CANIdentifier`, `UuidJSONField` is `UUIDJSONField`,
  `UuidWriteValue` is `UUIDWriteValue`, `AIThermistorIexChannel` is
  `AIThermistorIExChannel`, and `AIThermistorVexChannel` is `AIThermistorVExChannel`.
  Python and TypeScript: `SvgDrawing` is `SVGDrawing`. TypeScript:
  `aiThermistorIexChannelZ` and `aiThermistorVexChannelZ` are `aiThermistorIExChannelZ`
  and `aiThermistorVExChannelZ`. Rename these in your scripts.
