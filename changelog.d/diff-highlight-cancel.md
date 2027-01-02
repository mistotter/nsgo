### Fixed

- Stop highlighting a diff as soon as it goes, even where the lexer finds nothing to color. (#7917 by @houko)

### Security

- Update regexp2 to v2.20.0, past its stack overflow on deeply nested groups (GHSA-v7h7-2qgc-qrhh). (#7917 by @houko)
