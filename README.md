# go-tools
Tools so small in go that they don't deserve their own repo.

| Package | |
| - | - |
| time | [![DOC](https://img.shields.io/badge/godoc-reference-blue.svg)](https://pkg.go.dev/github.com/mvndaai/go-tools/time)|
| redact | [![DOC](https://img.shields.io/badge/godoc-reference-blue.svg)](https://pkg.go.dev/github.com/mvndaai/go-tools/redact)|
| wasmexec | [![DOC](https://img.shields.io/badge/godoc-reference-blue.svg)](https://pkg.go.dev/github.com/mvndaai/go-tools/wasmexec) Command: point a page at the CDN `wasm_exec.js` matching your Go or TinyGo version, with an integrity hash. `go get -tool github.com/mvndaai/go-tools/wasmexec@latest`, then `go tool wasmexec -compiler tinygo -out web/wasm_exec_src.js` |