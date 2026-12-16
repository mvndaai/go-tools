package main

import (
	"bytes"
	"crypto/sha512"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeRoot makes a compiler root containing wasm_exec.js at rel.
func fakeRoot(t *testing.T, rel, content string) string {
	t.Helper()
	root := t.TempDir()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

// fakeCommands answers commands from a table keyed by the full command line.
func fakeCommands(answers map[string]string) commandFunc {
	return func(name string, args ...string) (string, error) {
		line := strings.Join(append([]string{name}, args...), " ")
		out, ok := answers[line]
		if !ok {
			return "", errors.New("unexpected command: " + line)
		}
		return out, nil
	}
}

func TestResolveGo(t *testing.T) {
	for _, tc := range []struct{ version, rel string }{
		{"go1.27.3", "lib/wasm/wasm_exec.js"},  // Go 1.24 and later
		{"go1.20.2", "misc/wasm/wasm_exec.js"}, // before the move
		{"go1.27rc1", "lib/wasm/wasm_exec.js"},
	} {
		root := fakeRoot(t, tc.rel, "glue")
		src, err := Resolve("go", DefaultCDN+"/", fakeCommands(map[string]string{
			"go env GOVERSION GOROOT": tc.version + "\n" + root,
		}))
		if err != nil {
			t.Fatalf("%s: %v", tc.version, err)
		}
		want := "https://cdn.jsdelivr.net/gh/golang/go@" + tc.version + "/" + tc.rel
		if src.URL != want || src.Version != tc.version || src.Local != filepath.Join(root, filepath.FromSlash(tc.rel)) {
			t.Errorf("%s: got %+v, want URL %s", tc.version, src, want)
		}
	}
}

func TestResolveTinyGo(t *testing.T) {
	root := fakeRoot(t, "targets/wasm_exec.js", "glue")
	src, err := Resolve("tinygo", DefaultCDN, fakeCommands(map[string]string{
		"tinygo version":        "tinygo version 0.45.0 darwin/arm64 (using go version go1.27.3 and LLVM version 22.1.4)",
		"tinygo env TINYGOROOT": root,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if src.URL != "https://cdn.jsdelivr.net/gh/tinygo-org/tinygo@v0.45.0/targets/wasm_exec.js" || src.Version != "v0.45.0" {
		t.Errorf("got %+v", src)
	}
}

func TestResolveRejectsUntagged(t *testing.T) {
	root := fakeRoot(t, "lib/wasm/wasm_exec.js", "glue")
	if _, err := Resolve("go", DefaultCDN, fakeCommands(map[string]string{
		"go env GOVERSION GOROOT": "devel go1.28-abc123 Tue Dec 1\n" + root,
	})); err == nil || !strings.Contains(err.Error(), "not a tagged Go release") {
		t.Errorf("devel go: err = %v", err)
	}
	if _, err := Resolve("tinygo", DefaultCDN, fakeCommands(map[string]string{
		"tinygo version": "tinygo version 0.46.0-dev-abc123 darwin/arm64",
	})); err == nil || !strings.Contains(err.Error(), "not a tagged release") {
		t.Errorf("dev tinygo: err = %v", err)
	}
	if _, err := Resolve("gccgo", DefaultCDN, fakeCommands(nil)); err == nil {
		t.Error("unknown compiler: no error")
	}
}

func TestResolveMissingFile(t *testing.T) {
	root := t.TempDir()
	if _, err := Resolve("go", DefaultCDN, fakeCommands(map[string]string{
		"go env GOVERSION GOROOT": "go1.27.3\n" + root,
	})); err == nil || !strings.Contains(err.Error(), "no wasm_exec.js") {
		t.Errorf("err = %v", err)
	}
}

func TestIntegrity(t *testing.T) {
	root := fakeRoot(t, "f.js", "hello")
	got, err := Integrity(filepath.Join(root, "f.js"))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha512.Sum384([]byte("hello"))
	if want := "sha384-" + base64.StdEncoding.EncodeToString(sum[:]); got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

func TestReplaceMarked(t *testing.T) {
	page := []byte("a <!-- wasmexec --><script src=old></script><!-- /wasmexec --> b")
	got, err := ReplaceMarked(page, "<script src=new></script>")
	if err != nil {
		t.Fatal(err)
	}
	if want := "a <!-- wasmexec --><script src=new></script><!-- /wasmexec --> b"; string(got) != want {
		t.Errorf("got %s", got)
	}
	// Running again is a no-op apart from the new content.
	if again, _ := ReplaceMarked(got, "<script src=new></script>"); !bytes.Equal(again, got) {
		t.Errorf("not idempotent: %s", again)
	}
	for _, bad := range []string{"no markers", "<!-- wasmexec --> no end", "<!-- /wasmexec --> end first <!-- wasmexec -->"} {
		if _, err := ReplaceMarked([]byte(bad), "x"); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}

func TestRunFormats(t *testing.T) {
	root := fakeRoot(t, "targets/wasm_exec.js", "glue")
	cmds := fakeCommands(map[string]string{
		"tinygo version":        "tinygo version 0.45.0 linux/amd64",
		"tinygo env TINYGOROOT": root,
	})
	url := "https://cdn.jsdelivr.net/gh/tinygo-org/tinygo@v0.45.0/targets/wasm_exec.js"

	var out bytes.Buffer
	if err := run([]string{"-compiler", "tinygo", "-var", "glue"}, &out, cmds); err != nil {
		t.Fatal(err)
	}
	if s := out.String(); !strings.Contains(s, "window.glue = {") || !strings.Contains(s, `url: "`+url+`"`) || !strings.Contains(s, `integrity: "sha384-`) {
		t.Errorf("js:\n%s", s)
	}

	out.Reset()
	if err := run([]string{"-compiler", "tinygo", "-format", "tag"}, &out, cmds); err != nil {
		t.Fatal(err)
	}
	if s := out.String(); !strings.HasPrefix(s, `<script src="`+url+`" integrity="sha384-`) || !strings.HasSuffix(s, "crossorigin=\"anonymous\"></script>\n") {
		t.Errorf("tag: %s", s)
	}

	page := filepath.Join(t.TempDir(), "index.html")
	if err := os.WriteFile(page, []byte("<body>\n<!-- wasmexec --><!-- /wasmexec -->\n</body>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"-compiler", "tinygo", "-format", "html", "-out", page}, &out, cmds); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(page); !strings.Contains(string(b), `<!-- wasmexec --><script src="`+url) {
		t.Errorf("html:\n%s", b)
	}

	if err := run([]string{"-format", "html"}, &out, cmds); err == nil {
		t.Error("html without -out: no error")
	}
	if err := run([]string{"-compiler", "tinygo", "-format", "yaml"}, &out, cmds); err == nil {
		t.Error("bad format: no error")
	}
}
