# Changelog

## [0.1.4](https://github.com/ChafikGhourabi/devsweep/compare/v0.1.3...v0.1.4) (2026-12-11)


### Features

* add devsweep clean, trash and action log ([#8](https://github.com/ChafikGhourabi/devsweep/issues/8)) ([387b9ab](https://github.com/ChafikGhourabi/devsweep/commit/387b9abf05c5608d1f17e4cda15bc13e2600f909))


### Bug Fixes

* build with Go 1.27.5 for encoding/json fix (GO-2026-7038) ([#10](https://github.com/ChafikGhourabi/devsweep/issues/10)) ([9084abe](https://github.com/ChafikGhourabi/devsweep/commit/9084abe1142fad0b0a5d91bb3efb80b6ac2af786))

## [0.1.3](https://github.com/ChafikGhourabi/devsweep/compare/v0.1.2...v0.1.3) (2026-12-10)


### Features

* **cli:** stop on Ctrl-C without a partial report (exit 130) ([e0d5c1f](https://github.com/ChafikGhourabi/devsweep/commit/e0d5c1f6be290104501a141acbab9334b730a373))


### Bug Fixes

* **audit:** decide min_age before a child claims paths or inodes ([b24849d](https://github.com/ChafikGhourabi/devsweep/commit/b24849de196822c76abc4fb855edc54102767626))
* **audit:** drop min_age children whose age can't be fully checked ([9ae911e](https://github.com/ChafikGhourabi/devsweep/commit/9ae911e2aeaf575cd743cd1dbac740321da905cd))
* **audit:** drop partly excluded candidates and unsafe each_child children ([9b28c00](https://github.com/ChafikGhourabi/devsweep/commit/9b28c00c43eaf4ccc069d4a07499e1e684c7370d))
* **audit:** nil-safe provider loops and race-free warnings ([ff3004d](https://github.com/ChafikGhourabi/devsweep/commit/ff3004db9e9f6a42a71898c392e3757579f07d3c))
* **audit:** provider warnings, risk validation, nil providers ([8d21479](https://github.com/ChafikGhourabi/devsweep/commit/8d21479404cf602bb04727e74292e07d3b38af1d))
* **busy:** fail closed on unexpected lsof errors and empty ps; cover VS Code paths ([9cbdd09](https://github.com/ChafikGhourabi/devsweep/commit/9cbdd09a5ddd7a908db530335b07a2deda54f185))
* **busy:** treat failed checks as busy; tighten VS Code pattern ([16259d6](https://github.com/ChafikGhourabi/devsweep/commit/16259d6f182bc2e9ba0018d3da97841662c7d200))
* **cli:** inspect shows skip reasons with items; second Ctrl-C kills ([48ceeaa](https://github.com/ChafikGhourabi/devsweep/commit/48ceeaaa61bb719c654653ee25d61eccaf9c677b))
* **cli:** say move/export to trash for backup items ([269b9f8](https://github.com/ChafikGhourabi/devsweep/commit/269b9f8b80157e441c110e755341934774c1524d))
* **config:** allow empty trailing YAML documents ([6ade045](https://github.com/ChafikGhourabi/devsweep/commit/6ade0450ff2785ad0fae928f32048a8d8089675c))
* **config:** reject extra YAML documents ([e7c1ba4](https://github.com/ChafikGhourabi/devsweep/commit/e7c1ba44ee298748814aeab71b45529eba8433f7))
* **config:** reject unknown keys and negative day counts ([f4b6155](https://github.com/ChafikGhourabi/devsweep/commit/f4b61551ff33b58b5c8f2179b975c6ab6d42e210))
* harden audit output before clean (plan 3a) ([58ee534](https://github.com/ChafikGhourabi/devsweep/commit/58ee534218eb5757bb1483abe6898f18b2d75c81))
* **paths:** check target identity, not just spelling ([f854bb5](https://github.com/ChafikGhourabi/devsweep/commit/f854bb5db99bd273ef83ad49c7ac1b78c0a24d4b))
* **paths:** fail closed on partial resolution, bad home and malformed variables ([00a7a8e](https://github.com/ChafikGhourabi/devsweep/commit/00a7a8e1c813db1dac64baaf1404b55ae2014858))
* **paths:** one guard for target paths; reject unset variables ([e850867](https://github.com/ChafikGhourabi/devsweep/commit/e850867fd3ff736e71cd8065b6e6611d35d1d0b9))
* **providers:** cancellable stale walk, stable warning order, abs/ suffix ([02e0fa4](https://github.com/ChafikGhourabi/devsweep/commit/02e0fa40038f57b2d13f951bf3630f3b50ffc151))
* **providers:** fail-closed busy checks and tighter scope for simulators, AVDs and Docker ([5def838](https://github.com/ChafikGhourabi/devsweep/commit/5def83865c3c6832918add19b846b90118817e42))
* **providers:** IsAbs gate and busy group for simulators ([698bf24](https://github.com/ChafikGhourabi/devsweep/commit/698bf245a62c60ee19f3d14a1a0e2ebfc939801f))
* **providers:** stale projects count uncommitted work as activity ([a0185af](https://github.com/ChafikGhourabi/devsweep/commit/a0185afb3062a957a5c68db738516412886ac6f5))
* **rules:** check unknown fields through YAML aliases ([a018746](https://github.com/ChafikGhourabi/devsweep/commit/a018746f307d79818244eae567c4d9f405873060))
* **rules:** guard every rule path; unique keyed IDs for each_child rules ([f6b603d](https://github.com/ChafikGhourabi/devsweep/commit/f6b603d271ef50a2d9689885b547dd91086aeca3))
* **rules:** reject negative or orphan min_age_days and relative paths ([0d4c82b](https://github.com/ChafikGhourabi/devsweep/commit/0d4c82b02f1987d4255151fe6f08e245bbb6cd8e))
* **rules:** reject unknown fields per rule; warn on duplicate user rule IDs ([33cfa50](https://github.com/ChafikGhourabi/devsweep/commit/33cfa504d28b78fbd73d3527aeb35f70cb7f1120))

## [0.1.2](https://github.com/ChafikGhourabi/devsweep/compare/v0.1.1...v0.1.2) (2026-12-07)


### Features

* **audit:** add provider interface for tools with structured state ([3729058](https://github.com/ChafikGhourabi/devsweep/commit/37290581d07105eaef217b583cb3ab57c59c9045))
* **cli:** list, inspect and doctor providers ([1c52343](https://github.com/ChafikGhourabi/devsweep/commit/1c52343af2b47adfb669dedc25ddfdd0ef045043))
* providers for Xcode simulators and runtimes, Android emulators, Docker and stale projects ([09fa613](https://github.com/ChafikGhourabi/devsweep/commit/09fa6132006a5886048edf736052d8b4179a789f))
* **providers:** add Android emulators ([2795c5b](https://github.com/ChafikGhourabi/devsweep/commit/2795c5b1545d63ce6b73469a10c72455e464c231))
* **providers:** add Docker ([e016fdc](https://github.com/ChafikGhourabi/devsweep/commit/e016fdccbaf1fd75460e4cc7fc8977a6bb53cbca))
* **providers:** add stale project build folders ([6658f50](https://github.com/ChafikGhourabi/devsweep/commit/6658f50391705c4ddb14bec541fd07a84d76f4db))
* **providers:** add Xcode simulators and runtimes ([b9f81ed](https://github.com/ChafikGhourabi/devsweep/commit/b9f81ed202c0c300648b8e00dfd4373d71fcf57f))


### Bug Fixes

* **audit:** reject unsafe provider paths, skip rules colliding with provider IDs, add dev-tools check ([fd17f41](https://github.com/ChafikGhourabi/devsweep/commit/fd17f4134c75d68cc54f90a2dc3608286b87321f))
* **providers:** harden stale project roots and activity detection ([953a28a](https://github.com/ChafikGhourabi/devsweep/commit/953a28a08e6f81765fd191a7b5ca071d80bdda6e))
* **providers:** resolve symlinked roots, never treat home as a project, local-only Docker, no CLT dialog ([ed4abe1](https://github.com/ChafikGhourabi/devsweep/commit/ed4abe19f05fec209c4c592520ee8798ee340e1d))

## [0.1.1](https://github.com/ChafikGhourabi/devsweep/compare/v0.1.0...v0.1.1) (2026-11-30)


### Features

* show commit and build date in devsweep version ([fb53335](https://github.com/ChafikGhourabi/devsweep/commit/fb5333520e498258074ecf2f399ff9b4dfd850bd))
