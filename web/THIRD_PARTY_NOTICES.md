# Third-party notices

Code from others that the web app ships to browsers under a licence with
obligations beyond keeping a copyright line, and test data from others kept in
this repository. Add an entry when a dependency like that is added.

## sevenzip-wasm 26.6.0 (7-Zip 26.06, WebAssembly)

- **Used for:** the archive viewer's 7z and RAR support
  (`src/viewers/archive/sevenzip/`). Loaded only when such an archive is
  opened, in a Web Worker with no network access.
- **Package:** npm `sevenzip-wasm@26.6.0` (exact pin; released 2026-11-08),
  integrity `sha512-XnepAKRMjex1Ef3cOhNOsgB01Vsb6jbGnhYx+g1C00zx9/cCBM0ltJ4OM6Q/Ve+lg1kgBcEfVAwyhWLBx5zWIg==`.
  Built in CI from 7-Zip's official sources with npm provenance.
- **Source:** https://github.com/arktronic/sevenzip-wasm (build) and
  https://github.com/ip7z/7zip (7-Zip, by Igor Pavlov).
- **Licence:** GNU LGPL 2.1 or later, with the unRAR licence restriction; parts
  under BSD 3-clause (LZFSE, Zstandard decoders) and BSD 2-clause (XXH64).
  Full texts are served with the app at `/licenses/sevenzip-wasm.txt`
  (`public/licenses/sevenzip-wasm.txt`: the package's LICENSE and the LGPL 2.1).
- **How the LGPL is met:**
  - The library is a separate file, served unmodified
    (`/assets/sevenzip-wasm-<hash>.wasm`, byte-identical to the package's) with
    its JavaScript loader; our code only calls it. Anyone can replace it with a
    modified build of the same interface, and may modify and reverse engineer
    the app as far as needed to debug such changes (LGPL 2.1 §6).
  - The viewer says where it is used ("read with 7-Zip (LGPL)", linking the
    licence) and this file points to the source above.
- **unRAR restriction:** the RAR decoder in 7-Zip comes from unRAR source code.
  It may not be used to develop a RAR (WinRAR) compatible archiver. This app
  only reads RAR archives.

## libarchive test archives (tests only, not shipped)

`src/viewers/archive/fixtures/libarchive-*.rar` are RAR test archives from
libarchive's test suite (BSD 2-clause; the libarchive distribution as a whole
is copyright Tim Kientzle). Origin and the licence text: `src/viewers/archive/fixtures/README.md`.
