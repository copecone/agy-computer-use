fn main() {
    #[cfg(target_os = "linux")]
    {
        println!("cargo:rerun-if-changed=csrc/pw_capture.c");
        let pw = pkg_config::Config::new()
            .atleast_version("0.3")
            .probe("libpipewire-0.3")
            .expect("libpipewire-0.3 development headers are required on Linux");

        let mut build = cc::Build::new();
        build.file("csrc/pw_capture.c");
        for inc in pw.include_paths {
            build.include(inc);
        }
        build.flag_if_supported("-Wno-unused-parameter");
        build.compile("pw_capture");
    }
}
