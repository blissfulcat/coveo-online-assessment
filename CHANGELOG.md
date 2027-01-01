# Changelog

## [1.1.0](https://github.com/blissfulcat/coveo-online-assessment/compare/v1.0.0...v1.1.0) (2027-01-01)


### Features

* **cli:** condense notes, compact AWS errors, and add --verbose flag ([#27](https://github.com/blissfulcat/coveo-online-assessment/issues/27)) ([488fb06](https://github.com/blissfulcat/coveo-online-assessment/commit/488fb06c0f2e90f0f3fdbe43901b42797a20c579))
* **output:** add --csv output and refine table alignment and cost display ([#29](https://github.com/blissfulcat/coveo-online-assessment/issues/29)) ([9805ed4](https://github.com/blissfulcat/coveo-online-assessment/commit/9805ed41bad80f0cebdea1428817f779de5dd273))

## 1.0.0 (2026-12-29)


### Features

* **aws:** account discovery and region resolution ([#5](https://github.com/blissfulcat/coveo-online-assessment/issues/5)) ([9173eff](https://github.com/blissfulcat/coveo-online-assessment/commit/9173eff3ac04bf70c01274e35907c0f3930af279))
* **cli:** scaffold command, flags and validation ([#3](https://github.com/blissfulcat/coveo-online-assessment/issues/3)) ([ea8e504](https://github.com/blissfulcat/coveo-online-assessment/commit/ea8e504a6939aa0d55ea76f131433ca0c4d812be))
* **cost:** monthly storage cost estimation ([#9](https://github.com/blissfulcat/coveo-online-assessment/issues/9)) ([693df43](https://github.com/blissfulcat/coveo-online-assessment/commit/693df4334b46fca57ffe368670ce6f00556b5ebb))
* **inventory:** S3 Inventory source (CSV, Parquet, ORC) ([#11](https://github.com/blissfulcat/coveo-online-assessment/issues/11)) ([aa7bd88](https://github.com/blissfulcat/coveo-online-assessment/commit/aa7bd886990eeea5e5af3831516da71f6af0eea7))
* **live:** ListObjectsV2 and ListObjectVersions scanner ([#13](https://github.com/blissfulcat/coveo-online-assessment/issues/13)) ([eed727a](https://github.com/blissfulcat/coveo-online-assessment/commit/eed727a653c833448b7d6e833ccc1a79f88ca2ad))
* **metrics:** CloudWatch storage metrics source ([#6](https://github.com/blissfulcat/coveo-online-assessment/issues/6)) ([97cbef1](https://github.com/blissfulcat/coveo-online-assessment/commit/97cbef1503e0d49b1ccdff5a677017aefed722f1))
* **output:** result model, units, table and JSON renderers ([#4](https://github.com/blissfulcat/coveo-online-assessment/issues/4)) ([2c12aed](https://github.com/blissfulcat/coveo-online-assessment/commit/2c12aed7013a9ae6183fc92115451f6c413820e3))


### Bug Fixes

* **output:** treat empty buckets as exact in last-modified totals and generalize overhead note ([#14](https://github.com/blissfulcat/coveo-online-assessment/issues/14)) ([d60d22c](https://github.com/blissfulcat/coveo-online-assessment/commit/d60d22cc2837b6d078b458f96f9d8c2957996bdf))
