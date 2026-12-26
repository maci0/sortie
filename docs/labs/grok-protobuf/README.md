# Reconstructed Grok CLI protobuf files

The `.proto` files behind [Protobuf definitions in the Grok CLI](../grok-protobuf-api.md), which records the method, the checks and the limits. Sortie does not build or import them.

| Folder | Files | Read from |
|---|---:|---|
| `javascript/` | 190 | the JavaScript bundles of grok CLI 2.0.25 and 2.0.15, at their original paths. Comments mark 12 guessed file names and what only the older build has |
| `rust/` | 5 | the native 2.0.25 binary: 81 messages the JavaScript lacks. File names are guessed, and comments mark unknown parts |

Extracted 2026-12-25. The definitions come from xAI's product and describe an undocumented API, which may change without notice. [Sortie's license](../../../LICENSE) does not cover them.

Compile from this folder:

```bash
(cd javascript && protoc -I. --descriptor_set_out=/tmp/js.pb $(find . -name '*.proto' | sed 's|^\./||'))
protoc -Irust -Ijavascript --descriptor_set_out=/tmp/rust.pb $(cd rust && find . -name '*.proto' | sed 's|^\./||')
```

[Protobuf lab](../grok-protobuf-api.md) · [Checking for changes](../grok-protobuf-api.md#checking-for-changes) · [Documentation](../../README.md)
