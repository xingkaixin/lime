# Lime

A fast, free, open-source native plain text editor modeled on Sublime Text — written in pure Go (`CGO_ENABLED=0`) on top of [MyGo](https://github.com/egoist/mygo).

[Website](https://lime.xingkaixin.me/) · [Try in Browser (WASM)](https://lime.xingkaixin.me/#demo) · [vs Sublime Text](https://lime.xingkaixin.me/sublime-text-alternative/) · [中文](https://lime.xingkaixin.me/zh/) · [Releases](https://github.com/xingkaixin/lime/releases)

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="website/preview-dark.png">
  <source media="(prefers-color-scheme: light)" srcset="website/preview-light.png">
  <img alt="Lime plain text editor showing Go source code, file side bar, open tabs, and status bar" src="website/preview-light.png" width="1120">
</picture>

## Highlights

- **Native GPU UI**: Rendered directly on the GPU via MyGo — no Electron, no webview.
- **Pure Go**: Single Go package built with `CGO_ENABLED=0` for macOS, Windows, and WebAssembly.
- **Sublime Text keybindings & command IDs**: Familiar platform keymaps out of the box, with a visual Shortcuts dialog and conflict detection.
- **Everyday editing**: Goto Anything (`:line` jumps), Command Palette, multiple carets (Quick Add Next, column cursors, split selection into lines), split pane layouts & tab dragging, regex Find & Replace, Hot Exit, and file Compare (side-by-side / unified).
- **Built-in Git workflow**: Side bar Changes (stage & commit) and History commit diffs, gutter minidiff, inline & gutter blame, and GitHub permalinks.
- **Included tools**: Integrated terminal, live Markdown preview, `lime` CLI, and 14 color schemes.
- **No plugins by design**: Everything ships in one fast binary with zero package setup or breakage. See [Lime vs Sublime Text](https://lime.xingkaixin.me/sublime-text-alternative/) for honest trade-offs.

## Download

Prebuilt installers for **macOS** (Apple silicon & Intel) and **Windows** (x64 & Arm64) are available on the [website](https://lime.xingkaixin.me/#download) and [GitHub Releases](https://github.com/xingkaixin/lime/releases/latest).

Want to try it without installing? Launch the [interactive WebAssembly demo](https://lime.xingkaixin.me/#demo) in your browser.

## Build from source

Requires Go (see [`go.mod`](go.mod)).

```sh
git clone https://github.com/xingkaixin/lime
cd lime
go tool mygo build
```

Development and verification commands (see [`mise.toml`](mise.toml)):

```sh
mise run dev              # Run desktop app with live reload
mise run site:dev         # Build and serve the WebAssembly website locally
go tool mygo vet .
go tool mygo i18n check .
CGO_ENABLED=0 go test ./...
```

## Documentation

Architecture notes and design decisions live in [`docs/`](docs/README.md).

## License

[MIT](LICENSE)
