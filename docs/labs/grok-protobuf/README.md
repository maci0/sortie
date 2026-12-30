# Reconstructed Grok CLI protobuf files

`.proto` files behind [Protobuf definitions in the Grok CLI](../grok-protobuf-api.md) (method, checks, limits); unbuilt/unimported by Sortie. Extracted 2026-12-25; xAI undocumented API (may change); outside [Sortie's license](../../../LICENSE).

- `javascript/` (190): grok CLI 2.0.25 & 2.0.15 JS bundles, original paths; comments mark 12 guessed names & 2.0.15-only defs.
- `rust/` (5): native 2.0.25 binary (81 JS-absent msgs); guessed names, comments mark unknowns.

Compile from here:

```bash
(cd javascript && protoc -I. --descriptor_set_out=/tmp/js.pb $(find . -name '*.proto' | sed 's|^\./||'))
protoc -Irust -Ijavascript --descriptor_set_out=/tmp/rust.pb $(cd rust && find . -name '*.proto' | sed 's|^\./||')
```

[Protobuf lab](../grok-protobuf-api.md) · [Checking for changes](../grok-protobuf-api.md#checking-for-changes) · [Documentation](../../README.md)
