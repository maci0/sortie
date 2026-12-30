# vLLM

Req: compatible `vllm` (`PATH`), runtime, model, accel drivers. `VLLM_MODEL` = worker path or model ID (uncached ID may download; use local path offline).

```sh
sortie run --backend=ssh --host=worker --env-file model.env -d --name inference vllm
sortie port inference 8000:8000
```

Query `http://127.0.0.1:8000/v1/models` once loaded. `127.0.0.1:8000`, no API auth (trusted worker/client only). No args. `VLLM_PORT` in the env file changes the remote port (update tunnel).
