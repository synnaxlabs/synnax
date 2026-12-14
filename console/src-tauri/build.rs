// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

use std::env;
use std::fs;
use std::path::PathBuf;

// Tauri imports entry points that only Common Controls v6 has, and a program gets v6
// only from its manifest. `tauri-build` links the manifest only into binaries, so a
// test program that links Tauri does not start. We link it into each program instead.
const COMMON_CONTROLS_MANIFEST: &str = r#"
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0">
  <dependency>
    <dependentAssembly>
      <assemblyIdentity
        type="win32"
        name="Microsoft.Windows.Common-Controls"
        version="6.0.0.0"
        processorArchitecture="*"
        publicKeyToken="6595b64144ccf1df"
        language="*"
      />
    </dependentAssembly>
  </dependency>
</assembly>
"#;

fn main() {
    let mut attributes = tauri_build::Attributes::new();
    if env::var("CARGO_CFG_TARGET_ENV").as_deref() == Ok("msvc")
        && env::var("CARGO_CFG_TARGET_OS").as_deref() == Ok("windows")
    {
        attributes = attributes.windows_attributes(
            tauri_build::WindowsAttributes::new_without_app_manifest(),
        );
        let out_dir = PathBuf::from(env::var("OUT_DIR").expect("OUT_DIR is set"));
        let manifest = out_dir.join("common-controls.manifest");
        fs::write(&manifest, COMMON_CONTROLS_MANIFEST).expect("write the manifest");
        let resource = out_dir.join("common-controls.rc");
        let manifest_path = manifest.display().to_string().replace('\\', "\\\\");
        fs::write(&resource, format!("1 24 \"{manifest_path}\"\n"))
            .expect("write the manifest resource");
        embed_resource::compile_for_everything(&resource, embed_resource::NONE)
            .manifest_required()
            .expect("compile the manifest resource");
    }
    if let Err(error) = tauri_build::try_build(attributes) {
        println!("{error:#}");
        std::process::exit(1);
    }
}
