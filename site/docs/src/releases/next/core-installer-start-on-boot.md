---
section: minor
---

- The Windows installer of the Core now follows **Start service automatically on boot**
  when it installs a new service. Before, the Core started with Windows even when you
  cleared that option. For an install with no questions, use `/S /NOAUTOSTART`. An
  update keeps the setting of the service that you have. To change it, set **Startup
  type** to **Manual** in Windows Services. A first install and an uninstall are also
  about 10 seconds faster.
