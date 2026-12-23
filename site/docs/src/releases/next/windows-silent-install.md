---
section: breaking
topic: Windows installer
---

- With `/S`, the Windows installer of the Core now uses the defaults of its options
  page: it installs and starts the `SynnaxCore` service, with its data in
  `C:\ProgramData\Synnax\data`. Before, it installed no service. When the service
  exists, `/S` updates it as the installer window does. Before, it removed the service.
  Remove `synnax service install` from a script that runs it after `/S`. See
  [Run the Core as a service](/reference/enterprise/service).
