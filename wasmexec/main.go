// Command wasmexec points a web page at the wasm_exec.js that matches the
// compiler that built its WebAssembly.
//
// wasm_exec.js is the glue between the browser and a Go or TinyGo wasm binary,
// and it must come from the exact compiler version that built the binary.
// Instead of copying it into a repo, wasmexec finds the installed compiler's
// version, builds the jsDelivr URL for that release, and adds a subresource
// integrity hash of the compiler's own copy, so the browser refuses a CDN file
// that doesn't match.
//
// Run it right after building the wasm, with the same compiler:
//
//	GOOS=js GOARCH=wasm go build -o web/main.wasm ./cmd/wasm
//	wasmexec -out web/wasm_exec_src.js
//
//	tinygo build -o web/main.wasm -target wasm ./cmd/wasm
//	wasmexec -compiler tinygo -format html -out index.html
//
// Formats:
//
//	js    a script setting window.wasmExec = {url, integrity}; the page loads the
//	      URL itself (default)
//	tag   a <script src integrity crossorigin> tag
//	html  replaces whatever is between <!-- wasmexec --> and <!-- /wasmexec -->
//	      in the -out file with the tag
//
// Install as a tool dependency (Go 1.24+) and run with `go tool wasmexec`:
//
//	go get -tool github.com/mvndaai/go-tools/wasmexec@latest
package main

import (
	"bytes"
	"crypto/sha512"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// DefaultCDN serves files from GitHub repositories at a tag.
const DefaultCDN = "https://cdn.jsdelivr.net/gh"

func main() {
	if err := run(os.Args[1:], os.Stdout, execCommand); err != nil {
		fmt.Fprintln(os.Stderr, "wasmexec:", err)
		os.Exit(1)
	}
}

// commandFunc runs a program and returns its trimmed standard output.
type commandFunc func(name string, args ...string) (string, error)

func execCommand(name string, args ...string) (string, error) {
	var stderr bytes.Buffer
	cmd := exec.Command(name, args...)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("%s %s: %w %s", name, strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(string(out)), nil
}

func run(args []string, stdout io.Writer, command commandFunc) error {
	fs := flag.NewFlagSet("wasmexec", flag.ContinueOnError)
	compiler := fs.String("compiler", "go", "compiler that built the wasm: go or tinygo")
	format := fs.String("format", "js", "output: js, tag or html")
	out := fs.String("out", "", "file to write (required for html, which is updated in place); default stdout")
	varName := fs.String("var", "wasmExec", "global variable name for the js format")
	cdn := fs.String("cdn", DefaultCDN, "CDN base URL serving GitHub repos as <cdn>/<owner>/<repo>@<tag>/<path>")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %v", fs.Args())
	}

	src, err := Resolve(*compiler, *cdn, command)
	if err != nil {
		return err
	}
	integrity, err := Integrity(src.Local)
	if err != nil {
		return err
	}

	switch *format {
	case "js":
		return write(*out, stdout, []byte(JS(src, integrity, *varName)))
	case "tag":
		return write(*out, stdout, []byte(Tag(src.URL, integrity)+"\n"))
	case "html":
		if *out == "" {
			return errors.New("-format html needs -out, the HTML file to update")
		}
		page, err := os.ReadFile(*out)
		if err != nil {
			return err
		}
		updated, err := ReplaceMarked(page, Tag(src.URL, integrity))
		if err != nil {
			return fmt.Errorf("%s: %w", *out, err)
		}
		return os.WriteFile(*out, updated, 0o644)
	default:
		return fmt.Errorf("unknown -format %q (want js, tag or html)", *format)
	}
}

func write(path string, stdout io.Writer, data []byte) error {
	if path == "" {
		_, err := stdout.Write(data)
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

// Source is the wasm_exec.js for one installed compiler.
type Source struct {
	Compiler string // "go" or "tinygo"
	Version  string // as the release is tagged, e.g. "go1.27.3" or "v0.45.0"
	Local    string // the compiler's own copy
	URL      string // the same file on the CDN
}

var (
	goRelease     = regexp.MustCompile(`^go\d+\.\d+(\.\d+)?((rc|beta)\d+)?$`)
	tinygoVersion = regexp.MustCompile(`^tinygo version (\S+)`)
	tinygoRelease = regexp.MustCompile(`^\d+\.\d+\.\d+$`)
)

// Resolve finds the installed compiler's wasm_exec.js and its CDN URL.
func Resolve(compiler, cdn string, command commandFunc) (Source, error) {
	cdn = strings.TrimRight(cdn, "/")
	switch compiler {
	case "go":
		out, err := command("go", "env", "GOVERSION", "GOROOT")
		if err != nil {
			return Source{}, err
		}
		lines := strings.Split(out, "\n")
		if len(lines) != 2 {
			return Source{}, fmt.Errorf("unexpected `go env` output %q", out)
		}
		version, root := strings.TrimSpace(lines[0]), strings.TrimSpace(lines[1])
		if !goRelease.MatchString(version) {
			return Source{}, fmt.Errorf("%s is not a tagged Go release, so the CDN has no copy of its wasm_exec.js", version)
		}
		// Go 1.24 moved wasm_exec.js from misc/wasm to lib/wasm.
		for _, rel := range []string{"lib/wasm/wasm_exec.js", "misc/wasm/wasm_exec.js"} {
			local := filepath.Join(root, filepath.FromSlash(rel))
			if exists(local) {
				return Source{"go", version, local, fmt.Sprintf("%s/golang/go@%s/%s", cdn, version, rel)}, nil
			}
		}
		return Source{}, fmt.Errorf("no wasm_exec.js under %s", root)
	case "tinygo":
		out, err := command("tinygo", "version")
		if err != nil {
			return Source{}, err
		}
		m := tinygoVersion.FindStringSubmatch(out)
		if m == nil {
			return Source{}, fmt.Errorf("unexpected `tinygo version` output %q", out)
		}
		if !tinygoRelease.MatchString(m[1]) {
			return Source{}, fmt.Errorf("tinygo %s is not a tagged release, so the CDN has no copy of its wasm_exec.js", m[1])
		}
		root, err := command("tinygo", "env", "TINYGOROOT")
		if err != nil {
			return Source{}, err
		}
		const rel = "targets/wasm_exec.js"
		local := filepath.Join(root, filepath.FromSlash(rel))
		if !exists(local) {
			return Source{}, fmt.Errorf("no %s under %s", rel, root)
		}
		version := "v" + m[1]
		return Source{"tinygo", version, local, fmt.Sprintf("%s/tinygo-org/tinygo@%s/%s", cdn, version, rel)}, nil
	default:
		return Source{}, fmt.Errorf("unknown -compiler %q (want go or tinygo)", compiler)
	}
}

func exists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// Integrity returns the subresource integrity value ("sha384-…") of a file.
func Integrity(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha512.Sum384(data)
	return "sha384-" + base64.StdEncoding.EncodeToString(sum[:]), nil
}

// JS is a script that tells a page where to load wasm_exec.js from.
func JS(src Source, integrity, varName string) string {
	return fmt.Sprintf(`// Generated by wasmexec for %s %s. Do not edit.
// The wasm_exec.js matching the compiler that built the wasm; the browser
// refuses it if it doesn't match the compiler's own copy.
window.%s = {
  url: %q,
  integrity: %q,
};
`, src.Compiler, src.Version, varName, src.URL, integrity)
}

// Tag is a script tag that loads url, checked against integrity.
func Tag(url, integrity string) string {
	return fmt.Sprintf(`<script src="%s" integrity="%s" crossorigin="anonymous"></script>`, url, integrity)
}

const (
	startMarker = "<!-- wasmexec -->"
	endMarker   = "<!-- /wasmexec -->"
)

// ReplaceMarked replaces the text between the wasmexec markers with content.
func ReplaceMarked(page []byte, content string) ([]byte, error) {
	start := bytes.Index(page, []byte(startMarker))
	if start < 0 {
		return nil, fmt.Errorf("no %s marker", startMarker)
	}
	from := start + len(startMarker)
	end := bytes.Index(page[from:], []byte(endMarker))
	if end < 0 {
		return nil, fmt.Errorf("no %s marker after %s", endMarker, startMarker)
	}
	var b bytes.Buffer
	b.Write(page[:from])
	b.WriteString(content)
	b.Write(page[from+end:])
	return b.Bytes(), nil
}
