# Changelog

# 0.5.2 (2026-12-29)

## Documentation

- correct the fallback name of the policy pivot key (#54, [143331c](https://github.com/kirchdev/laravel-go-pbac/commit/143331c274702c286f572325c7ce6ea82ce7191f))

# 0.5.1 (2026-12-29)

## Documentation

- explain how stored ULID keys behave after the framework upgrade (#51, [eb804eb](https://github.com/kirchdev/laravel-go-pbac/commit/eb804ebbe4d90ae6cebde6324794deb15ffedaa5))

# 0.5.0 (2026-12-29)

## ⚠ BREAKING CHANGES

- require Laravel for Go v0.7.0 (#48, [7168b33](https://github.com/kirchdev/laravel-go-pbac/commit/7168b336640ac47029460e0096d15d427fa32fd8))

# 0.4.0 (2026-12-17)

## ⚠ BREAKING CHANGES

- add record access discovery and tighten authorization (#36, [8f66bdb](https://github.com/kirchdev/laravel-go-pbac/commit/8f66bdb915f092fb1d2cc60849a8a8250176e922))

## [0.3.0](https://github.com/kirchDev/laravel-go-pbac/compare/v0.2.0...v0.3.0) (2026-12-11)


### Features

* **docs:** add a contributing section and source the comparison ([#33](https://github.com/kirchDev/laravel-go-pbac/issues/33)) ([cee32a1](https://github.com/kirchDev/laravel-go-pbac/commit/cee32a10a6d67193162fbc51e5a4ffabce4ea229))

## [0.2.0](https://github.com/kirchDev/laravel-go-pbac/compare/v0.1.1...v0.2.0) (2026-12-11)


### ⚠ BREAKING CHANGES

* support Laravel for Go v0.3.0 ([#27](https://github.com/kirchDev/laravel-go-pbac/issues/27))
* add access policies independent of roles ([#22](https://github.com/kirchDev/laravel-go-pbac/issues/22))
* replace organisations with contexts ([#19](https://github.com/kirchDev/laravel-go-pbac/issues/19))

### Features

* add access policies independent of roles ([#22](https://github.com/kirchDev/laravel-go-pbac/issues/22)) ([1f5d9e5](https://github.com/kirchDev/laravel-go-pbac/commit/1f5d9e57f01e81205088c21585d1034bbaddd6db))
* add conditions to role permissions ([#21](https://github.com/kirchDev/laravel-go-pbac/issues/21)) ([bc4a600](https://github.com/kirchDev/laravel-go-pbac/commit/bc4a600c2da18ffafa4fe3ab3444970be31e2197))
* clean up access data for deleted models ([#28](https://github.com/kirchDev/laravel-go-pbac/issues/28)) ([60613ca](https://github.com/kirchDev/laravel-go-pbac/commit/60613cad3a020f52860d0b7df8bbaf6664c54ed9))
* let members inherit the roles of their team ([#20](https://github.com/kirchDev/laravel-go-pbac/issues/20)) ([c4da4d8](https://github.com/kirchDev/laravel-go-pbac/commit/c4da4d8e13363e73fa9bc8688f6101fa385e619d))
* replace organisations with contexts ([#19](https://github.com/kirchDev/laravel-go-pbac/issues/19)) ([e2ad6d5](https://github.com/kirchDev/laravel-go-pbac/commit/e2ad6d52e4faf82e26db3b5d39e6c368c485a039))
* support Laravel for Go v0.3.0 ([#27](https://github.com/kirchDev/laravel-go-pbac/issues/27)) ([4719280](https://github.com/kirchDev/laravel-go-pbac/commit/4719280e05eda325a448a4ccf81a6de5848f5528))

## [0.1.1](https://github.com/kirchDev/laravel-go-pbac/compare/v0.1.0...v0.1.1) (2026-12-08)


### Bug Fixes

* limit role sync to the active organisation ([0e904c3](https://github.com/kirchDev/laravel-go-pbac/commit/0e904c363e44635a359c6c47c046ad87b07a77ae)), closes [#10](https://github.com/kirchDev/laravel-go-pbac/issues/10)

## 0.1.0 (2026-12-02)


### Features

* port policy-based access control to go.laravel.com ([1de322d](https://github.com/kirchDev/laravel-go-pbac/commit/1de322d8dee3ca29a6c61ce97d321f611e5f6128))
