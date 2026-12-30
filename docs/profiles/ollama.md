# Ollama

Req: `ollama` (`PATH`), models, accel drivers. `ollama serve` on `127.0.0.1:11434`, cloud disabled. Unauth API (trusted worker/client only).

```sh
sortie run --backend=ssh --host=worker -d --name models ollama
sortie port models 11434:11434
```

Query `http://127.0.0.1:11434/api/tags`. Env: `OLLAMA_MODELS` (worker model dir), `OLLAMA_PORT` (remote port; update tunnel). No args.
