package toolchain

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ulikunitz/xz"
)

func makeTarXz(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	xw, err := xz.NewWriter(&buf)
	if err != nil {
		t.Fatalf("new xz writer: %v", err)
	}
	tw := tar.NewWriter(xw)
	for name, content := range files {
		hdr := &tar.Header{
			Name: name,
			Mode: 0o755,
			Size: int64(len(content)),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("write tar header %s: %v", name, err)
		}
		if _, err := tw.Write(content); err != nil {
			t.Fatalf("write tar body %s: %v", name, err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	if err := xw.Close(); err != nil {
		t.Fatalf("close xz: %v", err)
	}
	return buf.Bytes()
}

func makeRawZipEntries(t *testing.T, entries []struct {
	name    string
	mode    os.FileMode
	content []byte
}) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		hdr := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		if e.mode != 0 {
			hdr.SetMode(e.mode)
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatalf("create zip header %s: %v", e.name, err)
		}
		if _, err := w.Write(e.content); err != nil {
			t.Fatalf("write zip content %s: %v", e.name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	return buf.Bytes()
}

func makeRawTarGzEntries(t *testing.T, entries []tar.Header) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	for i := range entries {
		if err := tw.WriteHeader(&entries[i]); err != nil {
			t.Fatalf("write tar header %s: %v", entries[i].Name, err)
		}
		if entries[i].Size > 0 {
			if _, err := tw.Write(bytes.Repeat([]byte("a"), int(entries[i].Size))); err != nil {
				t.Fatalf("write tar body %s: %v", entries[i].Name, err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	if err := gw.Close(); err != nil {
		t.Fatalf("close gzip: %v", err)
	}
	return buf.Bytes()
}

func TestCatalogAssetMatchingAcrossAllDesktopTargets(t *testing.T) {
	type target struct {
		goos   string
		goarch string
		want   string // substring expected in selected asset name; "" means skip assertion
	}
	cases := []struct {
		toolID  string
		assets  []string
		targets []target
	}{
		{
			toolID: "java-analyzer",
			assets: []string{
				"java-analyzer-linux-aarch64.gz",
				"java-analyzer-linux-aarch64.gz.sha256",
				"java-analyzer-linux-x86_64.gz",
				"java-analyzer-linux-x86_64.gz.sha256",
				"java-analyzer-macos-aarch64.gz",
				"java-analyzer-macos-aarch64.gz.sha256",
				"java-analyzer-macos-x86_64.gz",
				"java-analyzer-macos-x86_64.gz.sha256",
				"java-analyzer-windows-aarch64.zip",
				"java-analyzer-windows-aarch64.zip.sha256",
				"java-analyzer-windows-x86_64.zip",
				"java-analyzer-windows-x86_64.zip.sha256",
			},
			targets: []target{
				{"darwin", "arm64", "java-analyzer-macos-aarch64.gz"},
				{"darwin", "amd64", "java-analyzer-macos-x86_64.gz"},
				{"linux", "amd64", "java-analyzer-linux-x86_64.gz"},
				{"linux", "arm64", "java-analyzer-linux-aarch64.gz"},
				{"windows", "amd64", "java-analyzer-windows-x86_64.zip"},
				{"windows", "arm64", "java-analyzer-windows-aarch64.zip"},
			},
		},
		{
			toolID: "deno",
			assets: []string{
				"deno-aarch64-apple-darwin.from-2.9.9.bsdiff",
				"deno-aarch64-apple-darwin.zip",
				"deno-aarch64-apple-darwin.zip.sha256sum",
				"deno-x86_64-apple-darwin.from-2.9.9.bsdiff",
				"deno-x86_64-apple-darwin.zip",
				"deno-x86_64-unknown-linux-gnu.zip",
				"deno-aarch64-unknown-linux-gnu.zip",
				"deno-x86_64-pc-windows-msvc.from-2.9.9.bsdiff",
				"deno-x86_64-pc-windows-msvc.zip",
				"deno-aarch64-pc-windows-msvc.zip",
			},
			targets: []target{
				{"darwin", "arm64", "deno-aarch64-apple-darwin.zip"},
				{"darwin", "amd64", "deno-x86_64-apple-darwin.zip"},
				{"linux", "amd64", "deno-x86_64-unknown-linux-gnu.zip"},
				{"linux", "arm64", "deno-aarch64-unknown-linux-gnu.zip"},
				{"windows", "amd64", "deno-x86_64-pc-windows-msvc.zip"},
				{"windows", "arm64", "deno-aarch64-pc-windows-msvc.zip"},
			},
		},
		{
			toolID: "zls",
			assets: []string{
				"zls-aarch64-macos.tar.xz",
				"zls-aarch64-macos.tar.xz.minisig",
				"zls-x86_64-macos.tar.xz",
				"zls-x86_64-macos.tar.xz.minisig",
				"zls-x86_64-linux.tar.xz",
				"zls-aarch64-linux.tar.xz",
				"zls-x86_64-windows.zip",
				"zls-aarch64-windows.zip",
			},
			targets: []target{
				{"darwin", "arm64", "zls-aarch64-macos.tar.xz"},
				{"darwin", "amd64", "zls-x86_64-macos.tar.xz"},
				{"linux", "amd64", "zls-x86_64-linux.tar.xz"},
				{"linux", "arm64", "zls-aarch64-linux.tar.xz"},
				{"windows", "amd64", "zls-x86_64-windows.zip"},
				{"windows", "arm64", "zls-aarch64-windows.zip"},
			},
		},
		{
			toolID: "codelldb",
			assets: []string{
				"codelldb-bootstrap.vsix",
				"codelldb-darwin-arm64.vsix",
				"codelldb-darwin-x64.vsix",
				"codelldb-linux-arm64.vsix",
				"codelldb-linux-armhf.vsix",
				"codelldb-linux-x64.vsix",
				"codelldb-win32-x64.vsix",
			},
			targets: []target{
				{"darwin", "arm64", "codelldb-darwin-arm64.vsix"},
				{"darwin", "amd64", "codelldb-darwin-x64.vsix"},
				{"linux", "amd64", "codelldb-linux-x64.vsix"},
				{"linux", "arm64", "codelldb-linux-arm64.vsix"},
				{"windows", "amd64", "codelldb-win32-x64.vsix"},
				{"windows", "arm64", "codelldb-win32-x64.vsix"},
			},
		},
		{
			toolID: "php-debug",
			assets: []string{"php-debug-1.40.2.vsix"},
			targets: []target{
				{"darwin", "arm64", "php-debug-1.40.2.vsix"},
				{"darwin", "amd64", "php-debug-1.40.2.vsix"},
				{"linux", "amd64", "php-debug-1.40.2.vsix"},
				{"linux", "arm64", "php-debug-1.40.2.vsix"},
				{"windows", "amd64", "php-debug-1.40.2.vsix"},
				{"windows", "arm64", "php-debug-1.40.2.vsix"},
			},
		},
		{
			toolID: "js-debug",
			assets: []string{
				"js-debug-dap-v1.151.0.tar.gz",
				"ms-vscode.js-debug.1.151.0.vsix",
			},
			targets: []target{
				{"darwin", "arm64", "js-debug-dap-v1.151.0.tar.gz"},
				{"linux", "amd64", "js-debug-dap-v1.151.0.tar.gz"},
				{"windows", "amd64", "js-debug-dap-v1.151.0.tar.gz"},
			},
		},
		{
			toolID: "netcoredbg",
			assets: []string{
				"netcoredbg-linux-amd64.tar.gz",
				"netcoredbg-linux-arm64.tar.gz",
				"netcoredbg-osx-arm64.zip",
				"netcoredbg-win64.zip",
			},
			targets: []target{
				{"darwin", "arm64", "netcoredbg-osx-arm64.zip"},
				{"linux", "amd64", "netcoredbg-linux-amd64.tar.gz"},
				{"linux", "arm64", "netcoredbg-linux-arm64.tar.gz"},
				{"windows", "amd64", "netcoredbg-win64.zip"},
				{"windows", "arm64", "netcoredbg-win64.zip"},
			},
		},
		{
			toolID: "roslyn",
			assets: []string{
				"microsoft.codeanalysis.languageserver.linux-arm64.zip",
				"microsoft.codeanalysis.languageserver.linux-x64.zip",
				"microsoft.codeanalysis.languageserver.osx-arm64.zip",
				"microsoft.codeanalysis.languageserver.osx-x64.zip",
				"microsoft.codeanalysis.languageserver.win-arm64.zip",
				"microsoft.codeanalysis.languageserver.win-x64.zip",
			},
			targets: []target{
				{"darwin", "arm64", "microsoft.codeanalysis.languageserver.osx-arm64.zip"},
				{"darwin", "amd64", "microsoft.codeanalysis.languageserver.osx-x64.zip"},
				{"linux", "amd64", "microsoft.codeanalysis.languageserver.linux-x64.zip"},
				{"linux", "arm64", "microsoft.codeanalysis.languageserver.linux-arm64.zip"},
				{"windows", "amd64", "microsoft.codeanalysis.languageserver.win-x64.zip"},
				{"windows", "arm64", "microsoft.codeanalysis.languageserver.win-arm64.zip"},
			},
		},
		{
			toolID: "omnisharp",
			assets: []string{
				"omnisharp-linux-arm64.tar.gz",
				"omnisharp-linux-bionic-arm64.tar.gz",
				"omnisharp-linux-musl-arm64.tar.gz",
				"omnisharp-linux-x64.tar.gz",
				"omnisharp-osx-arm64.tar.gz",
				"omnisharp-osx-x64.tar.gz",
				"omnisharp-win-arm64.zip",
				"omnisharp-win-x64.zip",
				"omnisharp.http-osx-arm64.tar.gz",
				"omnisharp.http-win-x64.zip",
				"SHA256SUMS",
			},
			targets: []target{
				{"darwin", "arm64", "omnisharp-osx-arm64.tar.gz"},
				{"darwin", "amd64", "omnisharp-osx-x64.tar.gz"},
				{"linux", "amd64", "omnisharp-linux-x64.tar.gz"},
				{"linux", "arm64", "omnisharp-linux-arm64.tar.gz"},
				{"windows", "amd64", "omnisharp-win-x64.zip"},
				{"windows", "arm64", "omnisharp-win-arm64.zip"},
			},
		},
		{
			toolID: "lemminx",
			assets: []string{
				"lemminx-linux-aarch_64.sha256",
				"lemminx-linux-aarch_64.zip",
				"lemminx-linux-x86_64.zip",
				"lemminx-osx-aarch_64.zip",
				"lemminx-osx-x86_64.zip",
				"lemminx-win32.zip",
				"vscode-xml-darwin-arm64-0.31.0.vsix",
			},
			targets: []target{
				{"darwin", "arm64", "lemminx-osx-aarch_64.zip"},
				{"darwin", "amd64", "lemminx-osx-x86_64.zip"},
				{"linux", "amd64", "lemminx-linux-x86_64.zip"},
				{"linux", "arm64", "lemminx-linux-aarch_64.zip"},
				{"windows", "amd64", "lemminx-win32.zip"},
				{"windows", "arm64", "lemminx-win32.zip"},
			},
		},
		{
			toolID: "clangd",
			assets: []string{
				"clangd-debug-symbols-windows-23.1.0.7z",
				"clangd-linux-23.1.0.zip",
				"clangd-mac-23.1.0.zip",
				"clangd-windows-23.1.0.zip",
				"clangd_indexing_tools-linux-23.1.0.zip",
				"clangd_indexing_tools-mac-23.1.0.zip",
				"clangd_indexing_tools-windows-23.1.0.zip",
			},
			targets: []target{
				{"darwin", "arm64", "clangd-mac-23.1.0.zip"},
				{"darwin", "amd64", "clangd-mac-23.1.0.zip"},
				{"linux", "amd64", "clangd-linux-23.1.0.zip"},
				{"windows", "amd64", "clangd-windows-23.1.0.zip"},
				{"windows", "arm64", "clangd-windows-23.1.0.zip"},
			},
		},
		{
			toolID: "slint-lsp",
			assets: []string{
				"figma-plugin.zip",
				"slint-compiler-Darwin-arm64.tar.gz",
				"slint-compiler-Windows-AMD64.tar.gz",
				"slint-lsp-universal-apple-darwin.tar.gz",
				"slint-lsp-x86_64-unknown-linux-gnu.tar.gz",
				"slint-lsp-aarch64-unknown-linux-gnu.tar.gz",
				"slint-lsp-x86_64-pc-windows-msvc.zip",
				"slint-lsp-aarch64-pc-windows-msvc.zip",
			},
			targets: []target{
				{"darwin", "arm64", "slint-lsp-universal-apple-darwin.tar.gz"},
				{"darwin", "amd64", "slint-lsp-universal-apple-darwin.tar.gz"},
				{"linux", "amd64", "slint-lsp-x86_64-unknown-linux-gnu.tar.gz"},
				{"linux", "arm64", "slint-lsp-aarch64-unknown-linux-gnu.tar.gz"},
				{"windows", "amd64", "slint-lsp-x86_64-pc-windows-msvc.zip"},
				{"windows", "arm64", "slint-lsp-aarch64-pc-windows-msvc.zip"},
			},
		},
		{
			toolID: "tinymist",
			assets: []string{
				"source.tar.gz",
				"tinymist-aarch64-apple-darwin.tar.gz",
				"tinymist-x86_64-apple-darwin.tar.gz",
				"tinymist-x86_64-unknown-linux-gnu.tar.gz",
				"tinymist-aarch64-unknown-linux-gnu.tar.gz",
				"tinymist-x86_64-pc-windows-msvc.zip",
				"tinymist-aarch64-pc-windows-msvc.zip",
				"tinymist-viewer-aarch64-apple-darwin.tar.gz",
				"tinymist-viewer-aarch64-unknown-linux-gnu.tar.gz",
				"tinymist-viewer-aarch64-pc-windows-msvc.zip",
				"tinymist-docs-tool-x86_64-pc-windows-msvc.zip",
				"tinymist-docs-tool-installer.sh",
				"tinymist-completions.tar.gz",
			},
			targets: []target{
				{"darwin", "arm64", "tinymist-aarch64-apple-darwin.tar.gz"},
				{"darwin", "amd64", "tinymist-x86_64-apple-darwin.tar.gz"},
				{"linux", "amd64", "tinymist-x86_64-unknown-linux-gnu.tar.gz"},
				{"linux", "arm64", "tinymist-aarch64-unknown-linux-gnu.tar.gz"},
				{"windows", "amd64", "tinymist-x86_64-pc-windows-msvc.zip"},
				{"windows", "arm64", "tinymist-aarch64-pc-windows-msvc.zip"},
			},
		},
		{
			toolID: "lua-language-server",
			assets: []string{
				"lua-language-server-3.19.4-darwin-arm64.tar.gz",
				"lua-language-server-3.19.4-darwin-x64.tar.gz",
				"lua-language-server-3.19.4-linux-x64.tar.gz",
				"lua-language-server-3.19.4-linux-arm64.tar.gz",
				"lua-language-server-3.19.4-submodules.zip",
				"lua-language-server-3.19.4-win32-x64.zip",
				"lua-language-server-3.19.4-win32-ia32.zip",
			},
			targets: []target{
				{"darwin", "arm64", "lua-language-server-3.19.4-darwin-arm64.tar.gz"},
				{"darwin", "amd64", "lua-language-server-3.19.4-darwin-x64.tar.gz"},
				{"linux", "amd64", "lua-language-server-3.19.4-linux-x64.tar.gz"},
				{"linux", "arm64", "lua-language-server-3.19.4-linux-arm64.tar.gz"},
				{"windows", "amd64", "lua-language-server-3.19.4-win32-x64.zip"},
				{"windows", "arm64", "lua-language-server-3.19.4-win32-x64.zip"},
			},
		},
		{
			toolID: "google-java-format",
			assets: []string{
				"google-java-format-2.0.0-all-deps.jar",
				"google-java-format-2.0.0-javadoc.jar",
				"google-java-format-2.0.0-sources.jar",
				"google-java-format-eclipse-plugin-2.0.0.jar",
				"google-java-format_darwin-arm64",
				"google-java-format_linux-arm64",
				"google-java-format_linux-x86-64",
				"google-java-format_windows-x86-64.exe",
			},
			targets: []target{
				{"darwin", "arm64", "google-java-format_darwin-arm64"},
				{"darwin", "amd64", "google-java-format-2.0.0-all-deps.jar"},
				{"linux", "amd64", "google-java-format_linux-x86-64"},
				{"linux", "arm64", "google-java-format_linux-arm64"},
				{"windows", "amd64", "google-java-format_windows-x86-64.exe"},
				{"windows", "arm64", "google-java-format-2.0.0-all-deps.jar"},
			},
		},
		{
			toolID: "ktfmt",
			assets: []string{
				"ktfmt-0.65.1-with-dependencies.jar",
				"ktfmt-0.65.1.jar",
				"ktfmt-linux-x86_64-0.65.1.tar.gz",
				"ktfmt-macos-aarch64-0.65.1.tar.gz",
				"ktfmt-windows-x86_64-0.65.1.zip",
			},
			targets: []target{
				{"darwin", "arm64", "ktfmt-macos-aarch64-0.65.1.tar.gz"},
				{"darwin", "amd64", "ktfmt-0.65.1-with-dependencies.jar"},
				{"linux", "amd64", "ktfmt-linux-x86_64-0.65.1.tar.gz"},
				{"linux", "arm64", "ktfmt-0.65.1-with-dependencies.jar"},
				{"windows", "amd64", "ktfmt-windows-x86_64-0.65.1.zip"},
				{"windows", "arm64", "ktfmt-0.65.1-with-dependencies.jar"},
			},
		},
		{
			toolID: "marksman",
			assets: []string{
				"marksman-linux-arm64",
				"marksman-linux-musl-arm64",
				"marksman-linux-musl-x64",
				"marksman-linux-x64",
				"marksman-macos",
				"marksman.exe",
			},
			targets: []target{
				{"darwin", "arm64", "marksman-macos"},
				{"darwin", "amd64", "marksman-macos"},
				{"linux", "amd64", "marksman-linux-x64"},
				{"linux", "arm64", "marksman-linux-arm64"},
				{"windows", "amd64", "marksman.exe"},
				{"windows", "arm64", "marksman.exe"},
			},
		},
		{
			toolID: "arduino-language-server",
			assets: []string{
				"0.7.7-checksums.txt",
				"arduino-language-server_0.7.7_Linux_32bit.tar.gz",
				"arduino-language-server_0.7.7_Linux_64bit.tar.gz",
				"arduino-language-server_0.7.7_Linux_ARM64.tar.gz",
				"arduino-language-server_0.7.7_macOS_64bit.tar.gz",
				"arduino-language-server_0.7.7_macOS_ARM64.tar.gz",
				"arduino-language-server_0.7.7_Windows_32bit.zip",
				"arduino-language-server_0.7.7_Windows_64bit.zip",
			},
			targets: []target{
				{"darwin", "arm64", "arduino-language-server_0.7.7_macOS_ARM64.tar.gz"},
				{"darwin", "amd64", "arduino-language-server_0.7.7_macOS_64bit.tar.gz"},
				{"linux", "amd64", "arduino-language-server_0.7.7_Linux_64bit.tar.gz"},
				{"linux", "arm64", "arduino-language-server_0.7.7_Linux_ARM64.tar.gz"},
				{"windows", "amd64", "arduino-language-server_0.7.7_Windows_64bit.zip"},
			},
		},
		{
			toolID: "haskell-language-server",
			assets: []string{
				"haskell-language-server-2.15.0.0-aarch64-apple-darwin.tar.xz",
				"haskell-language-server-2.15.0.0-x86_64-apple-darwin.tar.xz",
				"haskell-language-server-2.15.0.0-aarch64-linux-ubuntu2204.tar.xz",
				"haskell-language-server-2.15.0.0-x86_64-linux-deb11.tar.xz",
				"haskell-language-server-2.15.0.0-x86_64-mingw64.zip",
				"haskell-language-server-2.15.0.0-src.tar.gz",
			},
			targets: []target{
				{"darwin", "arm64", "haskell-language-server-2.15.0.0-aarch64-apple-darwin.tar.xz"},
				{"darwin", "amd64", "haskell-language-server-2.15.0.0-x86_64-apple-darwin.tar.xz"},
				{"linux", "amd64", "haskell-language-server-2.15.0.0-x86_64-linux-deb11.tar.xz"},
				{"linux", "arm64", "haskell-language-server-2.15.0.0-aarch64-linux-ubuntu2204.tar.xz"},
				{"windows", "amd64", "haskell-language-server-2.15.0.0-x86_64-mingw64.zip"},
			},
		},
		{
			toolID: "phpactor",
			assets: []string{"phpactor.phar"},
			targets: []target{
				{"darwin", "arm64", "phpactor.phar"},
				{"linux", "amd64", "phpactor.phar"},
				{"windows", "amd64", "phpactor.phar"},
			},
		},
		{
			toolID: "erlang_ls",
			assets: []string{
				"erlang_ls-linux-25.tar.gz",
				"erlang_ls-linux-27.tar.gz",
				"erlang_ls-macos-25.tar.gz",
				"erlang_ls-macos-27.tar.gz",
				"erlang_ls-windows-26.2.5.3.tar.gz",
			},
			targets: []target{
				{"darwin", "arm64", "erlang_ls-macos-27.tar.gz"},
				{"linux", "amd64", "erlang_ls-linux-27.tar.gz"},
				{"windows", "amd64", "erlang_ls-windows-26.2.5.3.tar.gz"},
			},
		},
		{
			toolID: "helm-ls",
			assets: []string{
				"helm_ls_darwin_arm64",
				"helm_ls_darwin_arm64.sha256sum",
				"helm_ls_darwin_amd64",
				"helm_ls_linux_amd64",
				"helm_ls_linux_arm64",
				"helm_ls_windows_amd64.exe",
			},
			targets: []target{
				{"darwin", "arm64", "helm_ls_darwin_arm64"},
				{"darwin", "amd64", "helm_ls_darwin_amd64"},
				{"linux", "amd64", "helm_ls_linux_amd64"},
				{"linux", "arm64", "helm_ls_linux_arm64"},
				{"windows", "amd64", "helm_ls_windows_amd64.exe"},
				{"windows", "arm64", "helm_ls_windows_amd64.exe"},
			},
		},
		{
			toolID: "biome",
			assets: []string{
				"biome-darwin-arm64",
				"biome-darwin-x64",
				"biome-linux-arm64",
				"biome-linux-arm64-musl",
				"biome-linux-x64",
				"biome-linux-x64-musl",
				"biome-win32-arm64.exe",
				"biome-win32-x64.exe",
			},
			targets: []target{
				{"darwin", "arm64", "biome-darwin-arm64"},
				{"darwin", "amd64", "biome-darwin-x64"},
				{"linux", "amd64", "biome-linux-x64"},
				{"linux", "arm64", "biome-linux-arm64"},
				{"windows", "amd64", "biome-win32-x64.exe"},
				{"windows", "arm64", "biome-win32-arm64.exe"},
			},
		},
		{
			toolID: "buf",
			assets: []string{
				"buf-Darwin-arm64.tar.gz",
				"buf-Darwin-x86_64.tar.gz",
				"buf-Linux-aarch64.tar.gz",
				"buf-Linux-x86_64.tar.gz",
				"buf-Windows-arm64.zip",
				"buf-Windows-x86_64.zip",
				"protoc-gen-buf-breaking-Darwin-arm64",
				"protoc-gen-buf-lint-Darwin-arm64",
			},
			targets: []target{
				{"darwin", "arm64", "buf-Darwin-arm64.tar.gz"},
				{"darwin", "amd64", "buf-Darwin-x86_64.tar.gz"},
				{"linux", "amd64", "buf-Linux-x86_64.tar.gz"},
				{"linux", "arm64", "buf-Linux-aarch64.tar.gz"},
				{"windows", "amd64", "buf-Windows-x86_64.zip"},
				{"windows", "arm64", "buf-Windows-arm64.zip"},
			},
		},
		{
			toolID: "phpantom",
			assets: []string{
				"phpantom_lsp-aarch64-apple-darwin.tar.gz",
				"phpantom_lsp-x86_64-apple-darwin.tar.gz",
				"phpantom_lsp-aarch64-unknown-linux-gnu.tar.gz",
				"phpantom_lsp-x86_64-unknown-linux-gnu.tar.gz",
				"phpantom_lsp-aarch64-pc-windows-msvc.zip",
				"phpantom_lsp-x86_64-pc-windows-msvc.zip",
				"phpantom_lsp-wasm32-wasip1.tar.gz",
			},
			targets: []target{
				{"darwin", "arm64", "phpantom_lsp-aarch64-apple-darwin.tar.gz"},
				{"darwin", "amd64", "phpantom_lsp-x86_64-apple-darwin.tar.gz"},
				{"linux", "amd64", "phpantom_lsp-x86_64-unknown-linux-gnu.tar.gz"},
				{"linux", "arm64", "phpantom_lsp-aarch64-unknown-linux-gnu.tar.gz"},
				{"windows", "amd64", "phpantom_lsp-x86_64-pc-windows-msvc.zip"},
				{"windows", "arm64", "phpantom_lsp-aarch64-pc-windows-msvc.zip"},
			},
		},
		{
			toolID: "clojure-lsp",
			assets: []string{
				"clojure-lsp",
				"clojure-lsp-native-linux-aarch64.zip",
				"clojure-lsp-native-linux-amd64.zip",
				"clojure-lsp-native-macos-aarch64.zip",
				"clojure-lsp-native-macos-amd64.zip",
				"clojure-lsp-native-windows-amd64.zip",
				"clojure-lsp-server.jar",
				"clojure-lsp-standalone.jar",
				"clojure-lsp.jar",
			},
			targets: []target{
				{"darwin", "arm64", "clojure-lsp-native-macos-aarch64.zip"},
				{"darwin", "amd64", "clojure-lsp-native-macos-amd64.zip"},
				{"linux", "amd64", "clojure-lsp-native-linux-amd64.zip"},
				{"linux", "arm64", "clojure-lsp-native-linux-aarch64.zip"},
				{"windows", "amd64", "clojure-lsp-native-windows-amd64.zip"},
				{"windows", "arm64", "clojure-lsp-standalone.jar"},
			},
		},
		{
			toolID: "ktlint",
			assets: []string{
				"ktlint",
				"ktlint-2.0.0.zip",
				"ktlint.asc",
				"ktlint.bat",
				"ktlint_darwin-arm64",
				"ktlint_linux-x86-64",
				"ktlint_windows-x86-64.exe",
			},
			targets: []target{
				{"darwin", "arm64", "ktlint_darwin-arm64"},
				{"darwin", "amd64", "ktlint-2.0.0.zip"},
				{"linux", "amd64", "ktlint_linux-x86-64"},
				{"linux", "arm64", "ktlint-2.0.0.zip"},
				{"windows", "amd64", "ktlint_windows-x86-64.exe"},
				{"windows", "arm64", "ktlint-2.0.0.zip"},
			},
		},
		{
			toolID: "texlab",
			assets: []string{
				"texlab-aarch64-linux.tar.gz",
				"texlab-aarch64-macos.tar.gz",
				"texlab-aarch64-windows.zip",
				"texlab-i686-windows.zip",
				"texlab-x86_64-alpine.tar.gz",
				"texlab-x86_64-linux.tar.gz",
				"texlab-x86_64-macos.tar.gz",
				"texlab-x86_64-windows.zip",
			},
			targets: []target{
				{"darwin", "arm64", "texlab-aarch64-macos.tar.gz"},
				{"darwin", "amd64", "texlab-x86_64-macos.tar.gz"},
				{"linux", "amd64", "texlab-x86_64-linux.tar.gz"},
				{"linux", "arm64", "texlab-aarch64-linux.tar.gz"},
				{"windows", "amd64", "texlab-x86_64-windows.zip"},
				{"windows", "arm64", "texlab-aarch64-windows.zip"},
			},
		},
	}

	for _, tc := range cases {
		spec, ok := LookupSpec(tc.toolID)
		if !ok {
			t.Fatalf("missing ToolSpec %q", tc.toolID)
		}
		candidates := make([]releaseCandidateAsset, 0, len(tc.assets))
		for _, a := range tc.assets {
			candidates = append(candidates, releaseCandidateAsset{Name: a, URL: "https://example.test/" + a})
		}
		for _, tgt := range tc.targets {
			got := selectBestPlatformAsset(candidates, "1.0.0", spec, tgt.goos, tgt.goarch)
			if got == nil {
				t.Errorf("%s (%s/%s): got nil asset, want %q", tc.toolID, tgt.goos, tgt.goarch, tgt.want)
				continue
			}
			if !strings.HasSuffix(got.URL, "/"+tgt.want) {
				t.Errorf("%s (%s/%s): selected %q, want %q", tc.toolID, tgt.goos, tgt.goarch, got.URL, tgt.want)
			}
		}
	}
}

func TestJavaDebugInstallFromOpenVSXAndMavenFallback(t *testing.T) {
	jarBytes := []byte("PK\x03\x04mock-java-debug-plugin-jar-0.53.2")
	vsixBytes := makeZip(t, map[string][]byte{
		"extension/package.json": []byte(`{"name":"vscode-java-debug"}`),
		"extension/server/com.microsoft.java.debug.plugin-0.53.2.jar": jarBytes,
	})

	var failOpenVSX bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/openvsx/vscjava/vscode-java-debug"):
			if failOpenVSX {
				http.Error(w, "upstream unavailable", http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"version":"0.60.1","files":{"download":"http://%s/files/vscjava.vscode-java-debug-0.60.1.vsix"}}`, r.Host)
		case r.URL.Path == "/files/vscjava.vscode-java-debug-0.60.1.vsix":
			_, _ = w.Write(vsixBytes)
		case r.URL.Path == "/maven/com/microsoft/java/com.microsoft.java.debug.plugin/maven-metadata.xml":
			w.Header().Set("Content-Type", "application/xml")
			_, _ = io.WriteString(w, `<metadata><versioning><release>0.53.1</release><latest>0.53.1</latest></versioning></metadata>`)
		case r.URL.Path == "/maven/com/microsoft/java/com.microsoft.java.debug.plugin/0.53.1/com.microsoft.java.debug.plugin-0.53.1.jar":
			_, _ = w.Write(jarBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	provider := &CompositeReleaseProvider{
		OpenVSX: &OpenVSXReleaseProvider{Client: srv.Client(), BaseURL: srv.URL + "/openvsx"},
		Maven:   &MavenCentralProvider{Client: srv.Client(), BaseURL: srv.URL + "/maven"},
	}
	spec, ok := LookupSpec("java-debug")
	if !ok {
		t.Fatal("java-debug spec missing")
	}

	// 1. Primary path: OpenVSX .vsix -> extracts plugin JAR and builds java-debug-adapter launcher.
	appData := t.TempDir()
	mgr := NewManager(appData, WithHTTPClient(srv.Client()), WithReleaseProvider(provider))
	state, err := mgr.InstallLatest(context.Background(), spec, nil)
	if err != nil {
		t.Fatalf("java-debug OpenVSX install failed: %v", err)
	}
	if state.ActiveVersion != "0.60.1" {
		t.Fatalf("ActiveVersion = %q, want 0.60.1", state.ActiveVersion)
	}
	res := mgr.Resolve(spec, ResolveOptions{Mode: ModeManagedOnly})
	if !res.Found || res.Source != SourceIDEManaged {
		t.Fatalf("resolved java-debug = %+v", res)
	}
	launcherBytes, err := os.ReadFile(res.Path)
	if err != nil {
		t.Fatalf("read launcher: %v", err)
	}
	if !strings.Contains(string(launcherBytes), "com.microsoft.java.debug.plugin-0.53.2.jar") {
		t.Fatalf("launcher does not reference extracted JAR: %q", string(launcherBytes))
	}
	if strings.Contains(string(launcherBytes), "java -jar") {
		t.Fatalf("java-debug OSGi bundle shim must not invoke java -jar: %q", string(launcherBytes))
	}
	extractedJar := filepath.Join(appData, "tools", "java-debug", "0.60.1", "extension", "server", "com.microsoft.java.debug.plugin-0.53.2.jar")
	if _, err := os.Stat(extractedJar); err != nil {
		t.Fatalf("extracted plugin JAR missing: %v", err)
	}
	bundleJar, ok := mgr.ManagedBundleJAR(spec)
	if !ok || bundleJar != extractedJar {
		t.Fatalf("ManagedBundleJAR = (%q, %v), want (%q, true)", bundleJar, ok, extractedJar)
	}

	// 2. Fallback path: OpenVSX fails -> Maven Central JAR installs cleanly.
	failOpenVSX = true
	appData2 := t.TempDir()
	mgr2 := NewManager(appData2, WithHTTPClient(srv.Client()), WithReleaseProvider(provider))
	state2, err := mgr2.InstallLatest(context.Background(), spec, nil)
	if err != nil {
		t.Fatalf("java-debug Maven fallback install failed: %v", err)
	}
	if state2.ActiveVersion != "0.53.1" {
		t.Fatalf("Maven fallback ActiveVersion = %q, want 0.53.1", state2.ActiveVersion)
	}
	res2 := mgr2.Resolve(spec, ResolveOptions{Mode: ModeManagedOnly})
	if !res2.Found {
		t.Fatalf("resolved Maven fallback java-debug = %+v", res2)
	}
	launcher2, err := os.ReadFile(res2.Path)
	if err != nil || !strings.Contains(string(launcher2), "com.microsoft.java.debug.plugin-0.53.1.jar") {
		t.Fatalf("Maven fallback launcher = %q, err=%v", string(launcher2), err)
	}
}

func TestEclipseJDTLSInstallMilestoneAndSnapshotFallback(t *testing.T) {
	jdtlsBin := platformBinaryName("jdtls")
	tarball := makeTarGz(t, map[string][]byte{
		"bin/" + jdtlsBin: []byte("#!/bin/sh\necho jdtls 1.64.0\n"),
	})

	var failMilestones bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/jdtls/milestones/":
			if failMilestones {
				http.NotFound(w, r)
				return
			}
			_, _ = io.WriteString(w, `<a href="1.62.0/">1.62.0</a><a href="1.64.0/">1.64.0</a><a href="1.63.0/">1.63.0</a>`)
		case "/jdtls/milestones/1.64.0/latest.txt":
			_, _ = io.WriteString(w, "jdt-language-server-1.64.0-202612071418.tar.gz\n")
		case "/jdtls/milestones/1.64.0/jdt-language-server-1.64.0-202612071418.tar.gz":
			_, _ = w.Write(tarball)
		case "/jdtls/snapshots/latest.txt":
			_, _ = io.WriteString(w, "jdt-language-server-1.65.0-202612181942.tar.gz\n")
		case "/jdtls/snapshots/jdt-language-server-1.65.0-202612181942.tar.gz":
			_, _ = w.Write(tarball)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	spec, _ := LookupSpec("jdtls")
	provider := &CompositeReleaseProvider{
		Eclipse: &EclipseJDTLSProvider{Client: srv.Client(), BaseURL: srv.URL + "/jdtls"},
	}

	mgr := NewManager(t.TempDir(), WithHTTPClient(srv.Client()), WithReleaseProvider(provider))
	state, err := mgr.InstallLatest(context.Background(), spec, nil)
	if err != nil {
		t.Fatalf("jdtls milestone install failed: %v", err)
	}
	if state.ActiveVersion != "1.64.0" {
		t.Fatalf("jdtls milestone version = %q, want 1.64.0", state.ActiveVersion)
	}
	if res := mgr.Resolve(spec, ResolveOptions{Mode: ModeManagedOnly}); !res.Found {
		t.Fatalf("jdtls milestone not resolved: %+v", res)
	}

	failMilestones = true
	mgr2 := NewManager(t.TempDir(), WithHTTPClient(srv.Client()), WithReleaseProvider(provider))
	state2, err := mgr2.InstallLatest(context.Background(), spec, nil)
	if err != nil {
		t.Fatalf("jdtls snapshot fallback install failed: %v", err)
	}
	if state2.ActiveVersion != "1.65.0" {
		t.Fatalf("jdtls snapshot version = %q, want 1.65.0", state2.ActiveVersion)
	}
}

func TestGroovyHashiCorpAndZigProviders(t *testing.T) {
	groovyVSIX := makeZip(t, map[string][]byte{
		"extension/bin/groovy-language-server-all.jar": []byte("PK\x03\x04groovy-jar"),
	})
	tfZip := makeZip(t, map[string][]byte{
		platformBinaryName("terraform-ls"): []byte("#!/bin/sh\necho 0.39.1\n"),
	})
	zigTarXz := makeTarXz(t, map[string][]byte{
		"zig-0.17.1/" + platformBinaryName("zig"): []byte("#!/bin/sh\necho 0.17.1\n"),
	})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/openvsx/cosven/easy-groovy"):
			_, _ = fmt.Fprintf(w, `{"version":"0.1.3","files":{"download":"http://%s/files/groovy.vsix"}}`, r.Host)
		case r.URL.Path == "/files/groovy.vsix":
			_, _ = w.Write(groovyVSIX)
		case r.URL.Path == "/hc/terraform-ls/index.json":
			_, _ = fmt.Fprintf(w, `{
				"versions": {
					"0.9.0": {"version":"0.9.0","builds":[{"os":"%s","arch":"%s","url":"http://%s/files/tf-old.zip"}]},
					"0.39.1": {"version":"0.39.1","builds":[{"os":"%s","arch":"%s","url":"http://%s/files/tf-0.39.1.zip"}]},
					"0.40.0-alpha1": {"version":"0.40.0-alpha1","builds":[{"os":"%s","arch":"%s","url":"http://%s/files/tf-alpha.zip"}]}
				}
			}`, runtime.GOOS, runtime.GOARCH, r.Host, runtime.GOOS, runtime.GOARCH, r.Host, runtime.GOOS, runtime.GOARCH, r.Host)
		case r.URL.Path == "/files/tf-0.39.1.zip":
			_, _ = w.Write(tfZip)
		case r.URL.Path == "/zig/index.json":
			key := zigPlatformKey(runtime.GOOS, runtime.GOARCH)
			_, _ = fmt.Fprintf(w, `{
				"master": {"%s": {"tarball":"http://%s/files/zig-master.tar.xz","shasum":"deadbeef"}},
				"0.17.1": {"%s": {"tarball":"http://%s/files/zig-0.17.1.tar.xz","shasum":"%s"}}
			}`, key, r.Host, key, r.Host, sha256Hex(zigTarXz))
		case r.URL.Path == "/files/zig-0.17.1.tar.xz":
			_, _ = w.Write(zigTarXz)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	provider := &CompositeReleaseProvider{
		OpenVSX:   &OpenVSXReleaseProvider{Client: srv.Client(), BaseURL: srv.URL + "/openvsx"},
		HashiCorp: &HashiCorpReleaseProvider{Client: srv.Client(), BaseURL: srv.URL + "/hc"},
		Zig:       &ZigReleaseProvider{Client: srv.Client(), BaseURL: srv.URL + "/zig"},
	}
	mgr := NewManager(t.TempDir(), WithHTTPClient(srv.Client()), WithReleaseProvider(provider))

	// 1. Groovy Language Server
	groovySpec, _ := LookupSpec("groovy-language-server")
	gs, err := mgr.InstallLatest(context.Background(), groovySpec, nil)
	if err != nil || gs.ActiveVersion != "0.1.3" {
		t.Fatalf("groovy install = (%+v, %v)", gs, err)
	}
	if res := mgr.Resolve(groovySpec, ResolveOptions{Mode: ModeManagedOnly}); !res.Found {
		t.Fatalf("groovy not resolved: %+v", res)
	}

	// 2. Terraform LS (must pick stable 0.39.1 over 0.9.0 and 0.40.0-alpha1!)
	tfSpec, _ := LookupSpec("terraform-ls")
	tfs, err := mgr.InstallLatest(context.Background(), tfSpec, nil)
	if err != nil || tfs.ActiveVersion != "0.39.1" {
		t.Fatalf("terraform-ls install = (%+v, %v)", tfs, err)
	}
	if res := mgr.Resolve(tfSpec, ResolveOptions{Mode: ModeManagedOnly}); !res.Found {
		t.Fatalf("terraform-ls not resolved: %+v", res)
	}

	// 3. Zig (.tar.xz pure-Go unpack + SHA-256 verification)
	zigSpec, _ := LookupSpec("zig")
	zs, err := mgr.InstallLatest(context.Background(), zigSpec, nil)
	if err != nil || zs.ActiveVersion != "0.17.1" {
		t.Fatalf("zig install = (%+v, %v)", zs, err)
	}
	if res := mgr.Resolve(zigSpec, ResolveOptions{Mode: ModeManagedOnly}); !res.Found {
		t.Fatalf("zig not resolved: %+v", res)
	}
}

func TestGitHubRecentReleaseFallbackAndTagPrefix(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/repos/Samsung/netcoredbg/releases/latest":
			// 3.2.0-1092 has osx-arm64 but NO osx-amd64!
			_, _ = fmt.Fprintf(w, `{"tag_name":"3.2.0-1092","assets":[{"name":"netcoredbg-osx-arm64.zip","browser_download_url":"http://%s/dl/netcoredbg-osx-arm64.zip"}]}`, r.Host)
		case "/repos/Samsung/netcoredbg/releases":
			// Recent list contains 3.1.3-1062 which has osx-amd64!
			_, _ = fmt.Fprintf(w, `[
				{"tag_name":"3.2.0-1092","assets":[{"name":"netcoredbg-osx-arm64.zip","browser_download_url":"http://%s/dl/netcoredbg-osx-arm64.zip"}]},
				{"tag_name":"3.1.3-1062","assets":[{"name":"netcoredbg-osx-amd64.tar.gz","browser_download_url":"http://%s/dl/netcoredbg-osx-amd64.tar.gz"}]}
			]`, r.Host, r.Host)
		case "/repos/oxc-project/oxc/releases":
			// Monorepo has oxlint first, oxfmt second!
			_, _ = fmt.Fprintf(w, `[
				{"tag_name":"oxlint_v1.99.0","assets":[{"name":"oxlint-aarch64-apple-darwin.tar.gz","browser_download_url":"http://%s/dl/oxlint.tar.gz"}]},
				{"tag_name":"oxfmt_v0.84.0","assets":[{"name":"oxfmt-aarch64-apple-darwin.tar.gz","browser_download_url":"http://%s/dl/oxfmt.tar.gz"}]}
			]`, r.Host, r.Host)
		case "/repos/example/empty-latest/releases/latest":
			_, _ = io.WriteString(w, `{"tag_name":"v2.0.0","assets":[]}`)
		case "/repos/example/empty-latest/releases":
			_, _ = fmt.Fprintf(w, `[
				{"tag_name":"v2.0.0","assets":[]},
				{"tag_name":"v1.9.0","assets":[{"name":"tool-darwin-arm64.tar.gz","browser_download_url":"http://%s/dl/tool-darwin-arm64.tar.gz"}]}
			]`, r.Host)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// 1. netcoredbg on darwin/amd64 scans past 3.2.0-1092 to 3.1.3-1062.
	netSpec, _ := LookupSpec("netcoredbg")
	pMacX64 := &GitHubReleaseProvider{Client: srv.Client(), APIBaseURL: srv.URL, GOOS: "darwin", GOARCH: "amd64"}
	info, err := pMacX64.LatestRelease(context.Background(), netSpec)
	if err != nil || info.Asset == nil || info.Version != "3.1.3-1062" || !strings.HasSuffix(info.Asset.URL, "netcoredbg-osx-amd64.tar.gz") {
		t.Fatalf("netcoredbg darwin/amd64 fallback = (%+v, %v)", info, err)
	}

	// 2. oxfmt filters by ReleaseTagPrefix "oxfmt_v" and skips oxlint_v1.99.0.
	oxSpec, _ := LookupSpec("oxfmt")
	pMacArm := &GitHubReleaseProvider{Client: srv.Client(), APIBaseURL: srv.URL, GOOS: "darwin", GOARCH: "arm64"}
	oxInfo, err := pMacArm.LatestRelease(context.Background(), oxSpec)
	if err != nil || oxInfo.Asset == nil || oxInfo.Version != "0.84.0" || !strings.HasSuffix(oxInfo.Asset.URL, "oxfmt.tar.gz") {
		t.Fatalf("oxfmt monorepo tag filter = (%+v, %v)", oxInfo, err)
	}

	// 3. Empty latest release falls back to previous release with binary asset.
	emptySpec := ToolSpec{ID: "empty-latest", Name: "EmptyLatest", BinaryName: "tool", GitHubRepo: "example/empty-latest"}
	emptyInfo, err := pMacArm.LatestRelease(context.Background(), emptySpec)
	if err != nil || emptyInfo.Asset == nil || emptyInfo.Version != "1.9.0" {
		t.Fatalf("empty-latest fallback = (%+v, %v)", emptyInfo, err)
	}
}

func TestVSIXPharNodeAndAliasUnpacking(t *testing.T) {
	codelldbVSIX := makeZip(t, map[string][]byte{
		"extension/adapter/" + platformBinaryName("codelldb"): []byte("#!/bin/sh\necho codelldb\n"),
	})
	phpDebugVSIX := makeZip(t, map[string][]byte{
		"extension/out/phpDebug.js": []byte("console.log('php-debug');\n"),
	})
	jsDebugTar := makeTarGz(t, map[string][]byte{
		"js-debug/src/dapDebugServer.js": []byte("console.log('js-debug');\n"),
	})
	lemminxZip := makeZip(t, map[string][]byte{
		"lemminx-osx-aarch_64": []byte("#!/bin/sh\necho lemminx\n"),
	})
	roslynZip := makeZip(t, map[string][]byte{
		"content/LanguageServer/" + platformBinaryName("Microsoft.CodeAnalysis.LanguageServer"): []byte("#!/bin/sh\necho roslyn\n"),
	})
	elixirZip := makeZip(t, map[string][]byte{
		"language_server.sh":  []byte("#!/bin/sh\necho elixir-ls\n"),
		"language_server.bat": []byte("@echo off\r\necho elixir-ls\r\n"),
	})
	phpactorPhar := []byte("#!/usr/bin/env php\n<?php echo 'phpactor';\n")
	zlsTarXz := makeTarXz(t, map[string][]byte{
		platformBinaryName("zls"): []byte("#!/bin/sh\necho zls\n"),
	})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/codelldb.vsix":
			_, _ = w.Write(codelldbVSIX)
		case "/php-debug.vsix":
			_, _ = w.Write(phpDebugVSIX)
		case "/js-debug.tar.gz":
			_, _ = w.Write(jsDebugTar)
		case "/lemminx.zip":
			_, _ = w.Write(lemminxZip)
		case "/roslyn.zip":
			_, _ = w.Write(roslynZip)
		case "/elixir-ls.zip":
			_, _ = w.Write(elixirZip)
		case "/phpactor.phar":
			_, _ = w.Write(phpactorPhar)
		case "/zls.tar.xz":
			_, _ = w.Write(zlsTarXz)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	mgr := NewManager(t.TempDir(), WithHTTPClient(srv.Client()))
	checks := []struct {
		id  string
		url string
	}{
		{"codelldb", "/codelldb.vsix"},
		{"php-debug", "/php-debug.vsix"},
		{"js-debug", "/js-debug.tar.gz"},
		{"lemminx", "/lemminx.zip"},
		{"roslyn", "/roslyn.zip"},
		{"elixir-ls", "/elixir-ls.zip"},
		{"phpactor", "/phpactor.phar"},
		{"zls", "/zls.tar.xz"},
	}
	for _, c := range checks {
		spec, ok := LookupSpec(c.id)
		if !ok {
			t.Fatalf("missing spec %s", c.id)
		}
		state, err := mgr.Install(context.Background(), spec, ReleaseAsset{
			Version: "1.0.0",
			URL:     srv.URL + c.url,
		}, nil)
		if err != nil {
			t.Fatalf("Install %s (%s) failed: %v", c.id, c.url, err)
		}
		if res := mgr.Resolve(spec, ResolveOptions{Mode: ModeManagedOnly}); !res.Found || res.Source != SourceIDEManaged {
			t.Fatalf("Resolve %s failed: %+v (state=%+v)", c.id, res, state)
		} else if c.id == "elixir-ls" {
			wantSuffix := "language_server.sh"
			if runtime.GOOS == "windows" {
				wantSuffix = "language_server.bat"
			}
			if !strings.HasSuffix(res.Path, wantSuffix) {
				t.Fatalf("elixir-ls resolved %q, want suffix %q", res.Path, wantSuffix)
			}
		}
	}

	// Verify OS-aware binary alias selection directly for both Unix and Windows.
	aliasDir := t.TempDir()
	for _, f := range []string{"language_server.bat", "language_server.sh"} {
		if err := os.WriteFile(filepath.Join(aliasDir, f), []byte("stub"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if rel, err := locateUnpackedBinaryForOS(aliasDir, "elixir-ls", []string{"language_server.sh", "language_server.bat"}, nil, "darwin"); err != nil || rel != "language_server.sh" {
		t.Fatalf("darwin elixir-ls alias = (%q, %v), want language_server.sh", rel, err)
	}
	if rel, err := locateUnpackedBinaryForOS(aliasDir, "elixir-ls.exe", []string{"language_server.sh", "language_server.bat"}, nil, "windows"); err != nil || rel != "language_server.bat" {
		t.Fatalf("windows elixir-ls alias = (%q, %v), want language_server.bat", rel, err)
	}

	// Verify PythonEntryPoint fallback (used by jdtls on Windows when no .exe/.bat exists).
	pyDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(pyDir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pyDir, "bin", "jdtls"), []byte("#!/usr/bin/env python3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	jdtSpec, _ := LookupSpec("jdtls")
	launcher, err := resolveOrWrapUnpackedBinary(pyDir, jdtSpec, "jdtls.exe", "/jdtls.tar.gz")
	if err != nil {
		t.Fatalf("jdtls PythonEntryPoint fallback failed: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(pyDir, launcher))
	if err != nil || !strings.Contains(string(data), "bin/jdtls") && !strings.Contains(string(data), `bin\jdtls`) {
		t.Fatalf("jdtls Python launcher content = %q, err=%v", string(data), err)
	}
}

func TestArchiveSecurityZipSlipSymlinksAndConfinement(t *testing.T) {
	appData := t.TempDir()
	mgr := NewManager(appData)
	spec, _ := LookupSpec("codelldb")

	evilZipSlip := makeRawZipEntries(t, []struct {
		name    string
		mode    os.FileMode
		content []byte
	}{
		{name: "../escaped.txt", mode: 0o644, content: []byte("pwned")},
	})
	evilZipSymlink := makeRawZipEntries(t, []struct {
		name    string
		mode    os.FileMode
		content []byte
	}{
		{name: "extension/adapter/codelldb", mode: os.ModeSymlink | 0o777, content: []byte("/etc/passwd")},
	})
	evilTarSlip := makeRawTarGzEntries(t, []tar.Header{
		{Name: "../../escaped.txt", Mode: 0o644, Size: 5, Typeflag: tar.TypeReg},
	})
	evilTarSymlink := makeRawTarGzEntries(t, []tar.Header{
		{Name: "bin/evil", Mode: 0o777, Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"},
	})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/zip-slip.vsix":
			_, _ = w.Write(evilZipSlip)
		case "/zip-symlink.vsix":
			_, _ = w.Write(evilZipSymlink)
		case "/tar-slip.tar.gz":
			_, _ = w.Write(evilTarSlip)
		case "/tar-symlink.tar.gz":
			_, _ = w.Write(evilTarSymlink)
		}
	}))
	defer srv.Close()
	mgr.httpClient = srv.Client()

	for _, path := range []string{"/zip-slip.vsix", "/zip-symlink.vsix", "/tar-slip.tar.gz", "/tar-symlink.tar.gz"} {
		_, err := mgr.Install(context.Background(), spec, ReleaseAsset{
			Version: "1.0.0",
			URL:     srv.URL + path,
		}, nil)
		if !errors.Is(err, ErrUnsafeArchiveEntry) {
			t.Errorf("Install(%s) error = %v, want ErrUnsafeArchiveEntry", path, err)
		}
	}
	if _, err := os.Stat(filepath.Join(appData, "tools", "escaped.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("zip-slip wrote outside unpack dir!")
	}
}

func TestPackageInstallersGemDotnetCargoAndDebugpyModule(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stub scripts require POSIX sh")
	}
	fakeBinDir := t.TempDir()
	writeStub := func(name, body string) string {
		p := filepath.Join(fakeBinDir, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\nset -e\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}

	fakeGem := writeStub("gem", `
BINDIR=""
while [ $# -gt 0 ]; do
  if [ "$1" = "--bindir" ]; then BINDIR="$2"; shift 2; continue; fi
  shift
done
mkdir -p "$BINDIR"
cat <<'EOF' > "$BINDIR/rdbg"
#!/bin/sh
echo "rdbg 1.13.3"
EOF
chmod +x "$BINDIR/rdbg"
`)
	fakeDotnet := writeStub("dotnet", `
TOOLPATH=""
while [ $# -gt 0 ]; do
  if [ "$1" = "--tool-path" ]; then TOOLPATH="$2"; shift 2; continue; fi
  shift
done
mkdir -p "$TOOLPATH"
cat <<'EOF' > "$TOOLPATH/fsautocomplete"
#!/bin/sh
if [ "$1" = "--version" ]; then
  echo "0.88.3"
  exit 0
fi
BODY='{"jsonrpc":"2.0","id":1,"result":{"capabilities":{}}}'
printf "Content-Length: %d\r\n\r\n%s" "${#BODY}" "$BODY"
exit 0
EOF
chmod +x "$TOOLPATH/fsautocomplete"
`)
	fakeCargo := writeStub("cargo", `
ROOT=""
while [ $# -gt 0 ]; do
  if [ "$1" = "--root" ]; then ROOT="$2"; shift 2; continue; fi
  shift
done
mkdir -p "$ROOT/bin"
cat <<'EOF' > "$ROOT/bin/nil"
#!/bin/sh
if [ "$1" = "--version" ]; then
  echo "nil 0.1.0"
  exit 0
fi
BODY='{"jsonrpc":"2.0","id":1,"result":{"capabilities":{}}}'
printf "Content-Length: %d\r\n\r\n%s" "${#BODY}" "$BODY"
exit 0
EOF
chmod +x "$ROOT/bin/nil"
`)
	// uv stub that installs debugpy as a module ONLY (no venv/bin/debugpy script!).
	fakeUV := writeStub("uv", `
if [ "$1" = "venv" ]; then
  VENV="$2"
  mkdir -p "$VENV/bin"
  cat <<'PY' > "$VENV/bin/python"
#!/bin/sh
if [ "$1" = "-m" ] && [ "$2" = "debugpy" ]; then
  echo "1.8.14"
  exit 0
fi
if [ "$1" = "-m" ] && [ "$2" = "debugpy.adapter" ]; then
  BODY='{"seq":1,"type":"response","request_seq":1,"command":"initialize","success":true,"body":{}}'
  printf "Content-Length: %d\r\n\r\n%s" "${#BODY}" "$BODY"
  exit 0
fi
exit 0
PY
  chmod +x "$VENV/bin/python"
  exit 0
fi
exit 0
`)

	mgr := NewManager(t.TempDir(), WithLookPath(func(name string) (string, error) {
		switch name {
		case "gem":
			return fakeGem, nil
		case "dotnet":
			return fakeDotnet, nil
		case "cargo":
			return fakeCargo, nil
		case "uv":
			return fakeUV, nil
		default:
			return "", os.ErrNotExist
		}
	}))

	// 1. rdbg via gem
	rdbgSpec, _ := LookupSpec("rdbg")
	if st, err := mgr.InstallLatest(context.Background(), rdbgSpec, nil); err != nil || st.ActiveVersion != "1.13.3" {
		t.Fatalf("rdbg gem install = (%+v, %v)", st, err)
	}
	if res := mgr.Resolve(rdbgSpec, ResolveOptions{Mode: ModeManagedOnly}); !res.Found {
		t.Fatalf("rdbg not resolved: %+v", res)
	}

	// 2. fsautocomplete via dotnet tool
	fsSpec, _ := LookupSpec("fsautocomplete")
	if st, err := mgr.InstallLatest(context.Background(), fsSpec, nil); err != nil || st.ActiveVersion != "0.88.3" {
		t.Fatalf("fsautocomplete dotnet tool install = (%+v, %v)", st, err)
	}

	// 3. nil via cargo --git
	nilSpec, _ := LookupSpec("nil")
	if st, err := mgr.InstallLatest(context.Background(), nilSpec, nil); err != nil || st.ActiveVersion != "0.1.0" {
		t.Fatalf("nil cargo install = (%+v, %v)", st, err)
	}

	// 4. debugpy via uv pip + generated PythonModule launcher
	dbgSpec, _ := LookupSpec("debugpy")
	if st, err := mgr.InstallLatest(context.Background(), dbgSpec, nil); err != nil || st.ActiveVersion != "1.8.14" {
		t.Fatalf("debugpy pip module install = (%+v, %v)", st, err)
	}
	if res := mgr.Resolve(dbgSpec, ResolveOptions{Mode: ModeManagedOnly}); !res.Found {
		t.Fatalf("debugpy managed launcher not resolved: %+v", res)
	}
}

func TestManagedInstallSourceCoverageAndRejectionInvariants(t *testing.T) {
	// Reject 32-bit Windows ia32 archive on windows/arm64.
	luaSpec, _ := LookupSpec("lua-language-server")
	if s := scorePlatformAssetForSpec("lua-language-server-3.19.4-win32-ia32.zip", luaSpec, "windows", "arm64"); s >= 0 {
		t.Fatalf("win32-ia32.zip must be rejected on windows/arm64, got score=%d", s)
	}

	// Reject tinymist-viewer, slint-compiler, protoc-gen-buf-*, wasm32, and submodules archives.
	tmSpec, _ := LookupSpec("tinymist")
	if s := scorePlatformAssetForSpec("tinymist-viewer-aarch64-apple-darwin.tar.gz", tmSpec, "darwin", "arm64"); s >= 0 {
		t.Fatalf("tinymist-viewer must be rejected, got score=%d", s)
	}
	slintSpec, _ := LookupSpec("slint-lsp")
	if s := scorePlatformAssetForSpec("slint-compiler-Darwin-arm64.tar.gz", slintSpec, "darwin", "arm64"); s >= 0 {
		t.Fatalf("slint-compiler must be rejected for slint-lsp, got score=%d", s)
	}
	bufSpec, _ := LookupSpec("buf")
	if s := scorePlatformAssetForSpec("protoc-gen-buf-lint-Darwin-arm64.tar.gz", bufSpec, "darwin", "arm64"); s >= 0 {
		t.Fatalf("protoc-gen-buf-lint must be rejected for buf, got score=%d", s)
	}
	for _, bad := range []string{
		"phpantom_lsp-wasm32-wasip1.tar.gz",
		"lua-language-server-3.19.4-submodules.zip",
		"texlab-x86_64-alpine.tar.gz",
		"LLVM-23.1.8-woa64.msi",
	} {
		if s := scorePlatformAssetForSpec(bad, ToolSpec{}, "darwin", "arm64"); s >= 0 {
			t.Errorf("bad asset %q must be rejected on darwin/arm64, got score=%d", bad, s)
		}
	}

	// Verify lldb-dap scans past llvmorg-23.1.8 to llvmorg-23.1.5 on darwin/arm64 and llvmorg-23.1.7 on windows/amd64,
	// and verify web fallback scans recent releases for tag-prefixed monorepos (oxfmt) and missing-arch latest tags (netcoredbg).
	webSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/repos/llvm/llvm-project/releases/latest":
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"tag_name":"llvmorg-23.1.8","assets":[
				{"name":"LLVM-23.1.8-Linux-X64.tar.xz","browser_download_url":"http://%s/dl/LLVM-23.1.8-Linux-X64.tar.xz"},
				{"name":"clang+llvm-23.1.8-aarch64-pc-windows-msvc.tar.xz","browser_download_url":"http://%s/dl/clang+llvm-23.1.8-aarch64-pc-windows-msvc.tar.xz"},
				{"name":"llvm-project-23.1.8.src.tar.xz","browser_download_url":"http://%s/dl/src.tar.xz"}
			]}`, r.Host, r.Host, r.Host)
		case "/api/repos/llvm/llvm-project/releases":
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `[
				{"tag_name":"llvmorg-23.1.8","assets":[{"name":"LLVM-23.1.8-Linux-X64.tar.xz","browser_download_url":"http://%s/dl/LLVM-23.1.8-Linux-X64.tar.xz"}]},
				{"tag_name":"llvmorg-23.1.7","assets":[{"name":"clang+llvm-23.1.7-x86_64-pc-windows-msvc.tar.xz","browser_download_url":"http://%s/dl/clang+llvm-23.1.7-x86_64-pc-windows-msvc.tar.xz"}]},
				{"tag_name":"llvmorg-23.1.5","assets":[{"name":"LLVM-23.1.5-macOS-ARM64.tar.xz","browser_download_url":"http://%s/dl/LLVM-23.1.5-macOS-ARM64.tar.xz"}]}
			]`, r.Host, r.Host, r.Host)
		case "/api/repos/oxc-project/oxc/releases":
			w.Header().Set("X-RateLimit-Remaining", "0")
			http.Error(w, "rate limited", http.StatusForbidden)
		case "/web/oxc-project/oxc/releases":
			_, _ = io.WriteString(w, `<a href="/oxc-project/oxc/releases/tag/oxlint_v1.99.0">oxlint</a><a href="/oxc-project/oxc/releases/tag/oxfmt_v0.84.0">oxfmt</a>`)
		case "/web/oxc-project/oxc/releases/expanded_assets/oxfmt_v0.84.0":
			_, _ = io.WriteString(w, `<a href="/oxc-project/oxc/releases/download/oxfmt_v0.84.0/oxfmt-aarch64-apple-darwin.tar.gz">dl</a>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer webSrv.Close()

	lldbSpec, _ := LookupSpec("lldb-dap")
	lldbMac := &GitHubReleaseProvider{Client: webSrv.Client(), APIBaseURL: webSrv.URL + "/api", GOOS: "darwin", GOARCH: "arm64"}
	if info, err := lldbMac.LatestRelease(context.Background(), lldbSpec); err != nil || info.Asset == nil || !strings.HasSuffix(info.Asset.URL, "LLVM-23.1.5-macOS-ARM64.tar.xz") {
		t.Fatalf("lldb-dap darwin/arm64 fallback = (%+v, %v)", info, err)
	}
	lldbWin := &GitHubReleaseProvider{Client: webSrv.Client(), APIBaseURL: webSrv.URL + "/api", GOOS: "windows", GOARCH: "amd64"}
	if info, err := lldbWin.LatestRelease(context.Background(), lldbSpec); err != nil || info.Asset == nil || !strings.HasSuffix(info.Asset.URL, "clang+llvm-23.1.7-x86_64-pc-windows-msvc.tar.xz") {
		t.Fatalf("lldb-dap windows/amd64 fallback = (%+v, %v)", info, err)
	}
	oxSpec, _ := LookupSpec("oxfmt")
	oxWeb := &GitHubReleaseProvider{Client: webSrv.Client(), APIBaseURL: webSrv.URL + "/api", WebBaseURL: webSrv.URL + "/web", GOOS: "darwin", GOARCH: "arm64"}
	if info, err := oxWeb.LatestRelease(context.Background(), oxSpec); err != nil || info.Asset == nil || info.Version != "0.84.0" || !strings.HasSuffix(info.Asset.URL, "oxfmt-aarch64-apple-darwin.tar.gz") {
		t.Fatalf("oxfmt web rate-limit fallback = (%+v, %v)", info, err)
	}

	// Verify CanInstall is false for SDK/runtime-bundled tools that publish no standalone assets.
	defaultMgr := NewManager(t.TempDir())
	for _, nonInstallable := range []string{
		"dart-language-server", "sourcekit-lsp", "metals", "ocamllsp", "nixd",
		"languageserver-jl", "r-languageserver", "powershell-editor-services", "godot", "rustfmt",
	} {
		spec, ok := LookupSpec(nonInstallable)
		if !ok {
			t.Errorf("missing ToolSpec %q", nonInstallable)
			continue
		}
		if defaultMgr.CanInstall(spec) {
			t.Errorf("SDK/runtime-bundled ToolSpec %q must not advertise CanInstall=true", nonInstallable)
		}
	}

	// Every standalone managed debugger and key language server must have an explicit install source.
	mustHaveSource := []string{
		"java-analyzer", "java-debug", "jdtls", "groovy-language-server", "terraform-ls", "zig", "zls",
		"roslyn", "omnisharp", "fsautocomplete", "csharpier", "lemminx",
		"codelldb", "lldb-dap", "js-debug", "php-debug", "netcoredbg", "dlv", "debugpy", "rdbg",
		"phpactor", "php-cs-fixer", "pint", "ruby-lsp", "solargraph", "rubocop",
		"basedpyright", "pyright", "pylsp", "ruff", "black", "vtsls", "typescript-language-server",
		"deno", "biome", "eslint", "tailwindcss-language-server", "prettier", "oxfmt",
		"gopls", "google-java-format", "kotlin-language-server", "ktfmt", "ktlint",
		"rust-analyzer", "clangd", "clang-format", "bash-language-server", "yaml-language-server",
		"taplo", "sqls", "docker-langserver", "buf", "protols", "lua-language-server",
		"elixir-ls", "erlang_ls", "haskell-language-server", "clojure-lsp", "nil",
		"neocmakelsp", "graphql-lsp", "prisma-language-server", "tinymist", "marksman",
		"slint-lsp", "arduino-language-server", "serve-d", "texlab", "helm-ls",
		"ols", "phpantom", "devcontainer",
	}
	for _, id := range mustHaveSource {
		spec, ok := LookupSpec(id)
		if !ok {
			t.Errorf("missing ToolSpec %q", id)
			continue
		}
		if !hasConfiguredReleaseSource(spec) && spec.PackageInstall == nil {
			t.Errorf("ToolSpec %q has neither a release source nor PackageInstall", id)
		}
	}
}

func TestLauncherCommandInjectionRejectionAndSafeQuoting(t *testing.T) {
	dir := t.TempDir()
	maliciousTargets := []string{
		`extension/$(id).jar`,
		`extension/foo"bar.jar`,
		`extension/foo'bar.jar`,
		"extension/`id`.jar",
		`extension/%COMSPEC%.jar`,
		`extension/a&calc.jar`,
		`extension/a|sh.jar`,
		`extension/a;id.jar`,
		`extension/a>out.jar`,
		`extension/a^b.jar`,
		"extension/a\nb.jar",
		"extension/a\rb.jar",
		"extension/a\x00b.jar",
		`../escape.jar`,
	}
	for _, goos := range []string{"darwin", "windows"} {
		for _, bad := range maliciousTargets {
			if _, err := writeManagedLauncherForOS(dir, "tool", "java", []string{"-jar"}, bad, goos); !errors.Is(err, ErrUnsafeArchiveEntry) {
				t.Errorf("writeManagedLauncherForOS(%q, %s) err = %v, want ErrUnsafeArchiveEntry", bad, goos, err)
			}
			if _, err := writeGemLauncherForOS(dir, "rdbg", bad, goos); !errors.Is(err, ErrUnsafeArchiveEntry) {
				t.Errorf("writeGemLauncherForOS(%q, %s) err = %v, want ErrUnsafeArchiveEntry", bad, goos, err)
			}
			if _, err := writeBundleShimForOS(dir, "java-debug-adapter", bad, goos); !errors.Is(err, ErrUnsafeArchiveEntry) {
				t.Errorf("writeBundleShimForOS(%q, %s) err = %v, want ErrUnsafeArchiveEntry", bad, goos, err)
			}
		}
	}

	maliciousModules := []string{
		"",
		"debugpy;id",
		"debugpy$(whoami)",
		"debugpy&calc",
		"%PATH%",
		"-flag",
		"a..b",
		"mod name",
	}
	for _, goos := range []string{"darwin", "windows"} {
		for _, badMod := range maliciousModules {
			if _, err := writePythonModuleLauncherForOS(dir, filepath.Join(dir, "venv"), "debugpy", badMod, goos); !errors.Is(err, ErrUnsafeArchiveEntry) {
				t.Errorf("writePythonModuleLauncherForOS(%q, %s) err = %v, want ErrUnsafeArchiveEntry", badMod, goos, err)
			}
		}
	}

	// Verify safe quoting for POSIX and DisableDelayedExpansion for Windows.
	posixName, err := writeManagedLauncherForOS(dir, "groovy-language-server", "java", []string{"-jar"}, "extension/bin/groovy-language-server-all.jar", "darwin")
	if err != nil {
		t.Fatalf("posix launcher: %v", err)
	}
	posixBytes, _ := os.ReadFile(filepath.Join(dir, posixName))
	if !strings.Contains(string(posixBytes), `exec java -jar "$DIR/"'extension/bin/groovy-language-server-all.jar' "$@"`) {
		t.Fatalf("unexpected POSIX launcher script: %q", string(posixBytes))
	}

	winName, err := writeManagedLauncherForOS(dir, "groovy-language-server.exe", "java", []string{"-jar"}, "extension/bin/groovy-language-server-all.jar", "windows")
	if err != nil {
		t.Fatalf("windows launcher: %v", err)
	}
	winBytes, _ := os.ReadFile(filepath.Join(dir, winName))
	if !strings.Contains(string(winBytes), "setlocal DisableDelayedExpansion\r\n") || !strings.Contains(string(winBytes), `java -jar "%~dp0extension\bin\groovy-language-server-all.jar" %*`) {
		t.Fatalf("unexpected Windows launcher script: %q", string(winBytes))
	}

	winGem, err := writeGemLauncherForOS(dir, "rdbg.exe", "bin/rdbg.bat", "windows")
	if err != nil {
		t.Fatalf("windows gem launcher: %v", err)
	}
	winGemBytes, _ := os.ReadFile(filepath.Join(dir, winGem))
	if !strings.Contains(string(winGemBytes), "setlocal DisableDelayedExpansion\r\n") {
		t.Fatalf("Windows gem launcher missing DisableDelayedExpansion: %q", string(winGemBytes))
	}

	winPy, err := writePythonModuleLauncherForOS(dir, filepath.Join(dir, "venv"), "debugpy.exe", "debugpy", "windows")
	if err != nil {
		t.Fatalf("windows py launcher: %v", err)
	}
	winPyBytes, _ := os.ReadFile(filepath.Join(dir, filepath.FromSlash(winPy)))
	if !strings.Contains(string(winPyBytes), "setlocal DisableDelayedExpansion\r\n") {
		t.Fatalf("Windows python module launcher missing DisableDelayedExpansion: %q", string(winPyBytes))
	}

	// End-to-end Install must reject a VSIX carrying a shell-injection JAR entry name.
	evilVSIX := makeZip(t, map[string][]byte{
		"extension/server/com.microsoft.java.debug.plugin-$(id).jar": []byte("PK\x03\x04bad"),
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(evilVSIX)
	}))
	defer srv.Close()
	mgr := NewManager(t.TempDir(), WithHTTPClient(srv.Client()))
	spec, _ := LookupSpec("java-debug")
	if _, err := mgr.Install(context.Background(), spec, ReleaseAsset{Version: "1.0.0", URL: srv.URL + "/bad.vsix"}, nil); !errors.Is(err, ErrUnsafeArchiveEntry) {
		t.Fatalf("Install with shell-injection JAR entry err = %v, want ErrUnsafeArchiveEntry", err)
	}
}

func TestWindowsLocateUnpackedCmdAndBatBinaries(t *testing.T) {
	cases := []struct {
		name       string
		binaryName string
		files      []string
		wantRel    string
	}{
		{
			name:       "npm vtsls.cmd",
			binaryName: "vtsls.exe",
			files:      []string{"node_modules/.bin/vtsls", "node_modules/.bin/vtsls.cmd"},
			wantRel:    "node_modules/.bin/vtsls.cmd",
		},
		{
			name:       "kotlin-language-server.bat",
			binaryName: "kotlin-language-server.exe",
			files:      []string{"server/bin/kotlin-language-server", "server/bin/kotlin-language-server.bat"},
			wantRel:    "server/bin/kotlin-language-server.bat",
		},
		{
			name:       "npm basedpyright-langserver.cmd",
			binaryName: "basedpyright-langserver.exe",
			files:      []string{"node_modules/.bin/basedpyright-langserver.cmd"},
			wantRel:    "node_modules/.bin/basedpyright-langserver.cmd",
		},
		{
			name:       "gem rdbg.bat",
			binaryName: "rdbg.exe",
			files:      []string{"bin/rdbg", "bin/rdbg.bat"},
			wantRel:    "bin/rdbg.bat",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			for _, f := range tc.files {
				full := filepath.Join(root, filepath.FromSlash(f))
				if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(full, []byte("stub"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			got, err := locateUnpackedBinaryForOS(root, tc.binaryName, nil, nil, "windows")
			if err != nil {
				t.Fatalf("locateUnpackedBinaryForOS(%q) failed: %v", tc.binaryName, err)
			}
			if got != tc.wantRel {
				t.Fatalf("locateUnpackedBinaryForOS(%q) = %q, want %q", tc.binaryName, got, tc.wantRel)
			}
		})
	}
}

func TestDownloadHTTPSRedirectDowngradeAndExpandedAssetsOrigins(t *testing.T) {
	// 1. Non-loopback http:// must be rejected.
	mgr := NewManager(t.TempDir())
	spec, _ := LookupSpec("ruff")
	if _, err := mgr.Install(context.Background(), spec, ReleaseAsset{
		Version: "1.0.0",
		URL:     "http://example.com/ruff.tar.gz",
	}, nil); !errors.Is(err, ErrInvalidDownloadURL) {
		t.Fatalf("non-loopback http Install err = %v, want ErrInvalidDownloadURL", err)
	}

	// 2. HTTPS -> HTTP downgrade redirect must be blocked even to loopback!
	httpDest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "downgraded")
	}))
	defer httpDest.Close()

	httpsSrc := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, httpDest.URL+"/payload.bin", http.StatusFound)
	}))
	defer httpsSrc.Close()

	mgrTLS := NewManager(t.TempDir(), WithHTTPClient(httpsSrc.Client()))
	if _, err := mgrTLS.Install(context.Background(), spec, ReleaseAsset{
		Version: "1.0.0",
		URL:     httpsSrc.URL + "/ruff.bin",
	}, nil); !errors.Is(err, ErrInvalidDownloadURL) {
		t.Fatalf("https->http redirect downgrade err = %v, want ErrInvalidDownloadURL", err)
	}

	// 3. Cross-host HTTPS redirect strips Authorization header.
	var receivedAuth string
	destTLS := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedAuth = r.Header.Get("Authorization")
		_, _ = io.WriteString(w, "ok")
	}))
	defer destTLS.Close()
	srcTLS := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, destTLS.URL+"/target", http.StatusFound)
	}))
	defer srcTLS.Close()

	tr := srcTLS.Client().Transport.(*http.Transport).Clone()
	tr.TLSClientConfig.InsecureSkipVerify = true
	authClient := &http.Client{Transport: tr}
	resp, err := doHTTPGetWithRetry(context.Background(), authClient, srcTLS.URL+"/start", http.Header{
		"Authorization": {"Bearer super-secret-token"},
	})
	if err != nil {
		t.Fatalf("cross-host https redirect failed: %v", err)
	}
	_ = resp.Body.Close()
	if receivedAuth != "" {
		t.Fatalf("cross-host redirect leaked Authorization header: %q", receivedAuth)
	}

	// 4. parseExpandedReleaseAssets rejects untrusted external HTTP/HTTPS and protocol-relative hrefs.
	htmlSnippet := `
		<a href="/org/repo/releases/download/v1.0.0/tool-darwin-arm64.tar.gz">rel</a>
		<a href="https://github.com/org/repo/releases/download/v1.0.0/tool-linux-x64.tar.gz">gh</a>
		<a href="https://objects.githubusercontent.com/org/repo/releases/download/v1.0.0/tool-win-x64.zip">ghcdn</a>
		<a href="http://evil.example/org/repo/releases/download/v1.0.0/evil-http.tar.gz">evil-http</a>
		<a href="https://evil.example/org/repo/releases/download/v1.0.0/evil-https.tar.gz">evil-https</a>
		<a href="//evil.example/org/repo/releases/download/v1.0.0/evil-proto-rel.tar.gz">evil-proto</a>
	`
	parsed := parseExpandedReleaseAssets(htmlSnippet, "https://github.com")
	if len(parsed) != 3 {
		t.Fatalf("parseExpandedReleaseAssets returned %d assets, want 3: %+v", len(parsed), parsed)
	}
	for _, a := range parsed {
		if strings.Contains(a.URL, "evil.example") {
			t.Fatalf("parseExpandedReleaseAssets accepted untrusted external URL: %s", a.URL)
		}
	}
}

func TestLocateMatchingJarRejectsUnmatchedPattern(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gson-2.11.0.jar"), []byte("PK\x03\x04dep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := locateMatchingJar(dir, "com.microsoft.java.debug.plugin"); !errors.Is(err, ErrBinaryNotFound) {
		t.Fatalf("locateMatchingJar with unmatched pattern err = %v, want ErrBinaryNotFound", err)
	}
	if got, err := locateMatchingJar(dir, ""); err != nil || got != "gson-2.11.0.jar" {
		t.Fatalf("locateMatchingJar with empty pattern = (%q, %v), want gson-2.11.0.jar", got, err)
	}
}

func TestRelocateVenvShebangsDirectAndSpaceSafeWrapper(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shebang relocation applies on Unix")
	}
	venv := t.TempDir()
	binDir := filepath.Join(venv, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	oldPrefix := "/tmp/Application Support/NativeIDEA/tools/basedpyright/.staging-123/unpacked/venv"
	newPrefix := "/tmp/Application Support/NativeIDEA/tools/basedpyright/1.40.2/venv"

	direct := filepath.Join(binDir, "direct-script")
	wrapped := filepath.Join(binDir, "wrapped-script")
	if err := os.WriteFile(direct, []byte("#!"+oldPrefix+"/bin/python\nprint('ok')\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wrapped, []byte("#!/bin/sh\n'''exec' '"+oldPrefix+"/bin/python' \"$0\" \"$@\"\n' '''\nimport sys\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	relocateVenvShebangs(venv, oldPrefix, newPrefix)

	gotDirect, _ := os.ReadFile(direct)
	if !strings.HasPrefix(string(gotDirect), "#!"+newPrefix+"/bin/python\n") {
		t.Fatalf("direct shebang not relocated: %q", string(gotDirect))
	}
	gotWrapped, _ := os.ReadFile(wrapped)
	if !strings.Contains(string(gotWrapped), "'''exec' '"+newPrefix+"/bin/python'") {
		t.Fatalf("space-safe wrapper shebang not relocated: %q", string(gotWrapped))
	}
}

func TestAssetScoringBoundariesAndProviderValidation(t *testing.T) {
	// 1. Version numbers containing 386 must NOT trigger 386 arch rejection.
	if s := scorePlatformAssetForSpec("tool-1.386.0-linux-amd64.tar.gz", ToolSpec{}, "linux", "amd64"); s < 100 {
		t.Fatalf("tool-1.386.0-linux-amd64.tar.gz should match linux/amd64, got score=%d", s)
	}
	if s := scorePlatformAssetForSpec("tool-1.0.0-linux-386.tar.gz", ToolSpec{}, "linux", "amd64"); s >= 0 {
		t.Fatalf("tool-1.0.0-linux-386.tar.gz must be rejected on linux/amd64, got score=%d", s)
	}

	// 2. linux+alpine and linux+android combinations must be rejected on desktop linux.
	for _, bad := range []string{
		"tool-linux-alpine-x64.tar.gz",
		"tool-linux-android-arm64.tar.gz",
	} {
		if s := scorePlatformAssetForSpec(bad, ToolSpec{}, "linux", "amd64"); s >= 0 {
			t.Errorf("%q must be rejected on linux/amd64, got score=%d", bad, s)
		}
		if s := scorePlatformAssetForSpec(bad, ToolSpec{}, "linux", "arm64"); s >= 0 {
			t.Errorf("%q must be rejected on linux/arm64, got score=%d", bad, s)
		}
	}

	// 3. Eclipse JDT.LS supports 2.x milestone hrefs and ignores stray non-href numbers.
	// 4. HashiCorp verifies SHA256SUMS and supports windows/arm64 -> windows/amd64 fallback.
	// 5. Zig hard-rejects missing shasum.
	tfZip := makeZip(t, map[string][]byte{platformBinaryName("terraform-ls"): []byte("tf")})
	tfSHA := sha256Hex(tfZip)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/jdtls/milestones/":
			_, _ = io.WriteString(w, `<!-- 9.9.9 not a link --><a href="1.64.0/">1.64.0</a><a href="2.1.0/">2.1.0</a>`)
		case "/jdtls/milestones/2.1.0/latest.txt":
			_, _ = io.WriteString(w, "jdt-language-server-2.1.0-202701010000.tar.gz\n")
		case "/hc/terraform-ls/index.json":
			_, _ = fmt.Fprintf(w, `{
				"versions": {
					"0.39.1": {
						"version": "0.39.1",
						"shasums": "terraform-ls_0.39.1_SHA256SUMS",
						"builds": [
							{"os":"windows","arch":"amd64","filename":"terraform-ls_0.39.1_windows_amd64.zip","url":"http://%s/files/tf.zip"}
						]
					}
				}
			}`, r.Host)
		case "/hc/terraform-ls/0.39.1/terraform-ls_0.39.1_SHA256SUMS":
			_, _ = fmt.Fprintf(w, "%s  terraform-ls_0.39.1_windows_amd64.zip\n", tfSHA)
		case "/zig/index.json":
			key := zigPlatformKey("darwin", "arm64")
			_, _ = fmt.Fprintf(w, `{"0.17.1": {"%s": {"tarball":"http://%s/files/zig.tar.xz","shasum":""}}}`, key, r.Host)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	jdtSpec, _ := LookupSpec("jdtls")
	ec := &EclipseJDTLSProvider{Client: srv.Client(), BaseURL: srv.URL + "/jdtls"}
	if info, err := ec.LatestRelease(context.Background(), jdtSpec); err != nil || info.Version != "2.1.0" {
		t.Fatalf("Eclipse 2.x milestone resolution = (%+v, %v), want 2.1.0", info, err)
	}

	tfSpec, _ := LookupSpec("terraform-ls")
	hc := &HashiCorpReleaseProvider{Client: srv.Client(), BaseURL: srv.URL + "/hc", GOOS: "windows", GOARCH: "arm64"}
	if info, err := hc.LatestRelease(context.Background(), tfSpec); err != nil || info.Asset == nil || info.Asset.SHA256 != tfSHA {
		t.Fatalf("HashiCorp windows/arm64 fallback + SHA256SUMS = (%+v, %v), want sha=%s", info, err, tfSHA)
	}

	zigSpec, _ := LookupSpec("zig")
	zp := &ZigReleaseProvider{Client: srv.Client(), BaseURL: srv.URL + "/zig", GOOS: "darwin", GOARCH: "arm64"}
	if _, err := zp.LatestRelease(context.Background(), zigSpec); !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("Zig empty shasum err = %v, want ErrChecksumMismatch", err)
	}
}

func TestJavaAnalyzerManagedInstallGzipAndZip(t *testing.T) {
	spec, ok := LookupSpec("java-analyzer")
	if !ok {
		t.Fatal("java-analyzer ToolSpec missing")
	}
	defaultMgr := NewManager(t.TempDir())
	if !defaultMgr.CanInstall(spec) {
		t.Fatal("java-analyzer must report CanInstall=true")
	}
	if !defaultMgr.CanCheckUpdates(spec) {
		t.Fatal("java-analyzer must report CanCheckUpdates=true")
	}
	if spec.GitHubRepo != "l0ng-ai/java-analyzer" {
		t.Fatalf("java-analyzer GitHubRepo = %q, want l0ng-ai/java-analyzer", spec.GitHubRepo)
	}

	var gzBuf bytes.Buffer
	gw := gzip.NewWriter(&gzBuf)
	_, _ = gw.Write([]byte("#!/bin/sh\necho java-analyzer 0.3.36\n"))
	_ = gw.Close()
	gzBytes := gzBuf.Bytes()

	zipBytes := makeZip(t, map[string][]byte{
		"java-analyzer.exe": []byte("MZ-java-analyzer"),
	})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/repos/l0ng-ai/java-analyzer/releases/latest":
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{
				"tag_name": "v0.3.36",
				"assets": [
					{"name":"java-analyzer-linux-aarch64.gz","browser_download_url":"http://%s/dl/java-analyzer-linux-aarch64.gz"},
					{"name":"java-analyzer-linux-aarch64.gz.sha256","browser_download_url":"http://%s/dl/java-analyzer-linux-aarch64.gz.sha256"},
					{"name":"java-analyzer-linux-x86_64.gz","browser_download_url":"http://%s/dl/java-analyzer-linux-x86_64.gz"},
					{"name":"java-analyzer-macos-aarch64.gz","browser_download_url":"http://%s/dl/java-analyzer-macos-aarch64.gz"},
					{"name":"java-analyzer-macos-x86_64.gz","browser_download_url":"http://%s/dl/java-analyzer-macos-x86_64.gz"},
					{"name":"java-analyzer-windows-aarch64.zip","browser_download_url":"http://%s/dl/java-analyzer-windows-aarch64.zip"},
					{"name":"java-analyzer-windows-x86_64.zip","browser_download_url":"http://%s/dl/java-analyzer-windows-x86_64.zip"}
				]
			}`, r.Host, r.Host, r.Host, r.Host, r.Host, r.Host, r.Host)
		case "/dl/java-analyzer-macos-aarch64.gz", "/dl/java-analyzer-macos-x86_64.gz",
			"/dl/java-analyzer-linux-aarch64.gz", "/dl/java-analyzer-linux-x86_64.gz":
			_, _ = w.Write(gzBytes)
		case "/dl/java-analyzer-windows-aarch64.zip", "/dl/java-analyzer-windows-x86_64.zip":
			_, _ = w.Write(zipBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// 1. Verify GitHubReleaseProvider resolves the right asset across all 6 targets.
	for _, target := range []struct {
		goos, goarch, wantSuffix string
	}{
		{"darwin", "arm64", "java-analyzer-macos-aarch64.gz"},
		{"darwin", "amd64", "java-analyzer-macos-x86_64.gz"},
		{"linux", "arm64", "java-analyzer-linux-aarch64.gz"},
		{"linux", "amd64", "java-analyzer-linux-x86_64.gz"},
		{"windows", "arm64", "java-analyzer-windows-aarch64.zip"},
		{"windows", "amd64", "java-analyzer-windows-x86_64.zip"},
	} {
		provider := &GitHubReleaseProvider{
			Client:     srv.Client(),
			APIBaseURL: srv.URL + "/api",
			GOOS:       target.goos,
			GOARCH:     target.goarch,
		}
		info, err := provider.LatestRelease(context.Background(), spec)
		if err != nil {
			t.Fatalf("LatestRelease(%s/%s): %v", target.goos, target.goarch, err)
		}
		if info.Version != "0.3.36" || info.Asset == nil || !strings.HasSuffix(info.Asset.URL, target.wantSuffix) {
			t.Fatalf("LatestRelease(%s/%s) = (%+v), want version 0.3.36 ending in %s", target.goos, target.goarch, info, target.wantSuffix)
		}
	}

	// 2. End-to-end InstallLatest on the host OS/arch unpacks and resolves cleanly.
	hostProvider := &GitHubReleaseProvider{
		Client:     srv.Client(),
		APIBaseURL: srv.URL + "/api",
	}
	mgr := NewManager(t.TempDir(), WithHTTPClient(srv.Client()), WithReleaseProvider(hostProvider))
	state, err := mgr.InstallLatest(context.Background(), spec, nil)
	if err != nil {
		t.Fatalf("InstallLatest(java-analyzer): %v", err)
	}
	if state.ActiveVersion != "0.3.36" {
		t.Fatalf("ActiveVersion = %q, want 0.3.36", state.ActiveVersion)
	}
	res := mgr.Resolve(spec, ResolveOptions{Mode: ModeManagedOnly})
	if !res.Found || res.Source != SourceIDEManaged || res.Version != "0.3.36" {
		t.Fatalf("Resolve(ModeManagedOnly) = %+v, want Found=true IDE-managed 0.3.36", res)
	}
}
