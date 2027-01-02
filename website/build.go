//go:build ignore

package main

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"image"
	"image/color"
	_ "image/jpeg"
	"image/png"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/image/draw"
)

const (
	out     = "build/site"
	siteURL = "https://lime.xingkaixin.me"
)

type sitePage struct {
	src    string
	dst    string
	path   string
	enPath string
	zhPath string
}

var sitePages = []sitePage{
	{src: "website/index.html", dst: "index.html", path: "/", enPath: "/", zhPath: "/zh/"},
	{src: "website/zh/index.html", dst: filepath.Join("zh", "index.html"), path: "/zh/", enPath: "/", zhPath: "/zh/"},
	{src: "website/online/index.html", dst: filepath.Join("online", "index.html"), path: "/online/", enPath: "/online/", zhPath: "/zh/online/"},
	{src: "website/zh/online/index.html", dst: filepath.Join("zh", "online", "index.html"), path: "/zh/online/", enPath: "/online/", zhPath: "/zh/online/"},
	{src: "website/shortcuts/index.html", dst: filepath.Join("shortcuts", "index.html"), path: "/shortcuts/", enPath: "/shortcuts/", zhPath: "/zh/shortcuts/"},
	{src: "website/zh/shortcuts/index.html", dst: filepath.Join("zh", "shortcuts", "index.html"), path: "/zh/shortcuts/", enPath: "/shortcuts/", zhPath: "/zh/shortcuts/"},
	{src: "website/sublime-text-alternative/index.html", dst: filepath.Join("sublime-text-alternative", "index.html"), path: "/sublime-text-alternative/", enPath: "/sublime-text-alternative/", zhPath: "/zh/sublime-text-alternative/"},
	{src: "website/zh/sublime-text-alternative/index.html", dst: filepath.Join("zh", "sublime-text-alternative", "index.html"), path: "/zh/sublime-text-alternative/", enPath: "/sublime-text-alternative/", zhPath: "/zh/sublime-text-alternative/"},
}

// demoFiles are the files the demo opens, as HEAD has them: enough to
// show Lime, few enough to load fast.
var demoFiles = []string{
	".gitignore", "AGENTS.md", "go.mod", "mise.toml", "mygo.json", "locales/en.json",
	"cmd/lime/main.go", "cmd/lime/commands.go", "cmd/lime/keys.go", "cmd/lime/find.go",
	"cmd/lime/settings.go", "cmd/lime/theme.go",
}

const demoCommits = 12

// demo is demo.<hash>.json: HEAD blobs in full, older blob versions as line
// deltas decoded lazily in git.js, and commits newest first.
type demo struct {
	Blobs   []string       `json:"blobs"`
	Deltas  [][]any        `json:"deltas,omitempty"`
	Commits []demoCommit   `json:"commits"`
	Parent  map[string]int `json:"parent"`
}

type demoCommit struct {
	Hash  string         `json:"hash"`
	Body  string         `json:"body"`
	Name  string         `json:"name"`
	Email string         `json:"email"`
	Time  int64          `json:"time"`
	Tree  map[string]int `json:"tree"`
}

type rawDemo struct {
	blobs   []string
	blobIdx map[string]int
	commits []demoCommit
	parent  map[string]int
}

func main() {
	fast := flag.Bool("fast", false, "skip precompression and Cloudflare output (for local site:dev)")
	flag.Parse()

	if err := os.RemoveAll(out); err != nil {
		log.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(out, "fonts"), 0o755); err != nil {
		log.Fatal(err)
	}

	tmpWasm := filepath.Join(out, "lime.wasm")
	// -gcflags=all=-l disables inlining, cutting compressed WASM by ~13.5%.
	wasm := exec.Command("go", "build", "-trimpath", "-gcflags=all=-l", "-ldflags=-s -w -X github.com/egoist/mygo.production=1 -X github.com/egoist/mygo.packageName=Lime -X github.com/egoist/mygo.packageIdentifier=me.xingkaixin.lime", "-tags=mygo_noinspector", "-o", tmpWasm, "./cmd/lime")
	wasm.Env = append(os.Environ(), "GOOS=js", "GOARCH=wasm", "CGO_ENABLED=0")
	wasm.Stdout, wasm.Stderr = os.Stdout, os.Stderr
	if err := wasm.Run(); err != nil {
		log.Fatal(err)
	}
	wasmBytes, err := os.ReadFile(tmpWasm)
	if err != nil {
		log.Fatal(err)
	}
	wasmName := "lime." + shortHash(wasmBytes) + ".wasm"
	wasmPath := filepath.Join(out, wasmName)
	if err := os.Rename(tmpWasm, wasmPath); err != nil {
		log.Fatal(err)
	}
	var wasmGz, wasmBr []byte
	if !*fast {
		wasmGz = compressGzip(wasmBytes)
		if err := os.WriteFile(wasmPath+".gz", wasmGz, 0o644); err != nil {
			log.Fatal(err)
		}
		wasmBr = compressBrotli(wasmBytes)
		if len(wasmBr) > 0 {
			if err := os.WriteFile(wasmPath+".br", wasmBr, 0o644); err != nil {
				log.Fatal(err)
			}
		}
	}

	rawIconPNG := renderIconPNG("resources/icon.png", 128)
	iconPNG := optimizePNG(rawIconPNG)
	iconName := "icon." + shortHash(iconPNG) + ".png"
	if err := os.WriteFile(filepath.Join(out, iconName), iconPNG, 0o644); err != nil {
		log.Fatal(err)
	}
	var iconAVIFName, iconWEBPName string
	if b := encodeAVIF(rawIconPNG); len(b) > 0 {
		iconAVIFName = "icon." + shortHash(b) + ".avif"
		if err := os.WriteFile(filepath.Join(out, iconAVIFName), b, 0o644); err != nil {
			log.Fatal(err)
		}
	}
	if b := encodeWebP(rawIconPNG); len(b) > 0 {
		iconWEBPName = "icon." + shortHash(b) + ".webp"
		if err := os.WriteFile(filepath.Join(out, iconWEBPName), b, 0o644); err != nil {
			log.Fatal(err)
		}
	}

	// PWA icons: apple-touch-icon (180px, opaque for iOS), standard 192/512,
	// and a 512px maskable icon with the mark inside the central 80% safe zone.
	iconBg := color.NRGBA{R: 7, G: 25, B: 44, A: 255}
	appleTouchPNG := renderOpaqueIconPNG("resources/icon.png", 180, 1.0, iconBg)
	if err := os.WriteFile(filepath.Join(out, "apple-touch-icon.png"), appleTouchPNG, 0o644); err != nil {
		log.Fatal(err)
	}
	icon192PNG := renderOpaqueIconPNG("resources/icon.png", 192, 1.0, iconBg)
	icon192Name := "icon-192." + shortHash(icon192PNG) + ".png"
	if err := os.WriteFile(filepath.Join(out, icon192Name), icon192PNG, 0o644); err != nil {
		log.Fatal(err)
	}
	icon512PNG := renderOpaqueIconPNG("resources/icon.png", 512, 1.0, iconBg)
	icon512Name := "icon-512." + shortHash(icon512PNG) + ".png"
	if err := os.WriteFile(filepath.Join(out, icon512Name), icon512PNG, 0o644); err != nil {
		log.Fatal(err)
	}
	iconMaskablePNG := renderOpaqueIconPNG("resources/icon.png", 512, 0.76, iconBg)
	iconMaskableName := "icon-512-maskable." + shortHash(iconMaskablePNG) + ".png"
	if err := os.WriteFile(filepath.Join(out, iconMaskableName), iconMaskablePNG, 0o644); err != nil {
		log.Fatal(err)
	}

	manifestJSON, err := json.MarshalIndent(map[string]any{
		"id":               "/",
		"name":             "Lime — Native Text Editor",
		"short_name":       "Lime",
		"description":      "Free, open-source native text editor with Sublime Text keybindings for macOS and Windows.",
		"lang":             "en",
		"start_url":        "/",
		"scope":            "/",
		"display":          "standalone",
		"background_color": "#f4f5ef",
		"theme_color":      "#f4f5ef",
		"launch_handler":   map[string]any{"client_mode": []string{"navigate-existing", "auto"}},
		"icons": []map[string]string{
			{"src": "/" + icon192Name, "sizes": "192x192", "type": "image/png", "purpose": "any"},
			{"src": "/" + icon512Name, "sizes": "512x512", "type": "image/png", "purpose": "any"},
			{"src": "/" + iconMaskableName, "sizes": "512x512", "type": "image/png", "purpose": "maskable"},
		},
		"shortcuts": []map[string]string{
			{"name": "Online Editor", "short_name": "Online", "url": "/online/"},
			{"name": "Shortcuts", "short_name": "Keys", "url": "/shortcuts/"},
			{"name": "vs Sublime Text", "short_name": "vs ST4", "url": "/sublime-text-alternative/"},
			{"name": "中文版", "short_name": "中文", "url": "/zh/"},
		},
	}, "", "  ")
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(out, "manifest.webmanifest"), append(manifestJSON, '\n'), 0o644); err != nil {
		log.Fatal(err)
	}

	ogName, ogW, ogH, hasOG := buildOGImage()
	previewLight := buildPreviewImage("website/preview-light.png", "preview-light")
	previewDark := buildPreviewImage("website/preview-dark.png", "preview-dark")

	copyFile("cmd/lime/fileicons/LICENSE-pierre-icons.md", "LICENSE-pierre-icons.md")

	fontMap := map[string]string{}
	fontEntries, err := os.ReadDir("cmd/lime/fileicons")
	if err != nil {
		log.Fatal(err)
	}
	for _, e := range fontEntries {
		if filepath.Ext(e.Name()) != ".ttf" {
			continue
		}
		b, err := os.ReadFile(filepath.Join("cmd/lime/fileicons", e.Name()))
		if err != nil {
			log.Fatal(err)
		}
		base := strings.TrimSuffix(e.Name(), ".ttf")
		hashed := "fonts/" + base + "." + shortHash(b) + ".ttf"
		if err := os.WriteFile(filepath.Join(out, hashed), b, 0o644); err != nil {
			log.Fatal(err)
		}
		fontMap[base] = hashed
	}
	fontMapJSON, err := json.Marshal(fontMap)
	if err != nil {
		log.Fatal(err)
	}

	demoBytes := buildDemoJSON()
	demoName := "demo." + shortHash(demoBytes) + ".json"
	if err := os.WriteFile(filepath.Join(out, demoName), demoBytes, 0o644); err != nil {
		log.Fatal(err)
	}

	wasmExecPath := filepath.Join(strings.TrimSpace(run(nil, "go", "env", "GOROOT")), "lib", "wasm", "wasm_exec.js")
	inlineJS := strings.Join([]string{
		mustRead("website/fs.js"),
		mustRead("website/git.js"),
		mustRead(wasmExecPath),
	}, ";\n")

	appHTML := mustRead("website/app.html")
	appHTML = strings.NewReplacer(
		"/*__INLINE_SCRIPTS__*/", inlineJS,
		"__WASM_URL__", wasmName,
		"__DEMO_URL__", demoName,
		"__FONT_URLS__", string(fontMapJSON),
	).Replace(appHTML)
	appDir := filepath.Join(out, "app")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "index.html"), []byte(appHTML), 0o644); err != nil {
		log.Fatal(err)
	}

	var cfg struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal([]byte(mustRead("mygo.json")), &cfg); err != nil {
		log.Fatal(err)
	}
	if cfg.Version == "" {
		log.Fatal("mygo.json: missing version")
	}

	sharedCSS := mustRead("website/style.css")
	sharedMobileJS := mustRead("website/mobile.js")
	transferBytes := len(wasmBytes)
	if len(wasmBr) > 0 {
		transferBytes = len(wasmBr)
	} else if len(wasmGz) > 0 {
		transferBytes = len(wasmGz)
	}
	wasmMB := fmt.Sprintf("%.1f MB", float64(transferBytes)/(1024*1024))
	renderPage := func(srcPath, dstRel string) {
		html := mustRead(srcPath)
		html = strings.ReplaceAll(html, "/*__SHARED_CSS__*/", sharedCSS)
		html = strings.ReplaceAll(html, "/*__SHARED_MOBILE_JS__*/", sharedMobileJS)
		if iconAVIFName != "" {
			html = strings.ReplaceAll(html, "__ICON_AVIF_URL__", iconAVIFName)
		} else {
			html = strings.ReplaceAll(html, `<source srcset="/__ICON_AVIF_URL__" type="image/avif">`, "")
			html = strings.ReplaceAll(html, `<source srcset="__ICON_AVIF_URL__" type="image/avif">`, "")
		}
		if iconWEBPName != "" {
			html = strings.ReplaceAll(html, "__ICON_WEBP_URL__", iconWEBPName)
		} else {
			html = strings.ReplaceAll(html, `<source srcset="/__ICON_WEBP_URL__" type="image/webp">`, "")
			html = strings.ReplaceAll(html, `<source srcset="__ICON_WEBP_URL__" type="image/webp">`, "")
		}
		if hasOG {
			html = strings.NewReplacer(
				"<!--__OG_IMAGE_START__-->\n", "",
				"<!--__OG_IMAGE_END__-->\n", "",
				"<!--__TWITTER_IMAGE_START__-->\n", "",
				"<!--__TWITTER_IMAGE_END__-->\n", "",
				"__OG_URL__", ogName,
				"__OG_WIDTH__", strconv.Itoa(ogW),
				"__OG_HEIGHT__", strconv.Itoa(ogH),
			).Replace(html)
		} else {
			html = stripBlock(html, "<!--__OG_IMAGE_START__-->", "<!--__OG_IMAGE_END__-->")
			html = stripBlock(html, "<!--__TWITTER_IMAGE_START__-->", "<!--__TWITTER_IMAGE_END__-->")
		}
		if previewLight.avif != "" {
			html = strings.ReplaceAll(html, "__PREVIEW_LIGHT_AVIF_URL__", previewLight.avif)
		} else {
			html = strings.ReplaceAll(html, `<source srcset="/__PREVIEW_LIGHT_AVIF_URL__" type="image/avif">`, "")
		}
		if previewLight.webp != "" {
			html = strings.ReplaceAll(html, "__PREVIEW_LIGHT_WEBP_URL__", previewLight.webp)
		} else {
			html = strings.ReplaceAll(html, `<source srcset="/__PREVIEW_LIGHT_WEBP_URL__" type="image/webp">`, "")
		}
		if previewDark.avif != "" {
			html = strings.ReplaceAll(html, "__PREVIEW_DARK_AVIF_URL__", previewDark.avif)
		} else {
			html = strings.ReplaceAll(html, `<source srcset="/__PREVIEW_DARK_AVIF_URL__" type="image/avif">`, "")
		}
		if previewDark.webp != "" {
			html = strings.ReplaceAll(html, "__PREVIEW_DARK_WEBP_URL__", previewDark.webp)
		} else {
			html = strings.ReplaceAll(html, `<source srcset="/__PREVIEW_DARK_WEBP_URL__" type="image/webp">`, "")
		}
		html = strings.NewReplacer(
			"__ICON_URL__", iconName,
			"__PREVIEW_LIGHT_PNG_URL__", previewLight.png,
			"__PREVIEW_DARK_PNG_URL__", previewDark.png,
			"__WASM_URL__", wasmName,
			"__WASM_MB__", wasmMB,
			"__DEMO_URL__", demoName,
			"__VERSION__", cfg.Version,
		).Replace(html)
		dst := filepath.Join(out, dstRel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			log.Fatal(err)
		}
		if err := os.WriteFile(dst, []byte(html), 0o644); err != nil {
			log.Fatal(err)
		}
	}

	for _, p := range sitePages {
		renderPage(p.src, p.dst)
	}

	const robotsTxt = "User-agent: *\nAllow: /\n\nSitemap: " + siteURL + "/sitemap.xml\n"
	if err := os.WriteFile(filepath.Join(out, "robots.txt"), []byte(robotsTxt), 0o644); err != nil {
		log.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(out, "sitemap.xml"), []byte(buildSitemapXML()), 0o644); err != nil {
		log.Fatal(err)
	}

	// Canonicalize non-trailing-slash directory URLs with 301 instead of
	// Cloudflare Assets' default 307 temporary redirect.
	var redirects strings.Builder
	for _, p := range sitePages {
		if p.path == "/" {
			continue
		}
		fmt.Fprintf(&redirects, "%s %s 301\n", strings.TrimSuffix(p.path, "/"), p.path)
	}
	redirects.WriteString("/app /app/ 301\n")
	if err := os.WriteFile(filepath.Join(out, "_redirects"), []byte(redirects.String()), 0o644); err != nil {
		log.Fatal(err)
	}

	var headers strings.Builder
	addImmutable := func(paths ...string) {
		for _, p := range paths {
			if p == "" {
				continue
			}
			headers.WriteString("/")
			headers.WriteString(strings.TrimPrefix(p, "/"))
			headers.WriteString("\n  Cache-Control: public, max-age=31536000, immutable\n\n")
		}
	}
	addImmutable(
		"fonts/*",
		wasmName,
		demoName,
		iconName,
		iconAVIFName,
		iconWEBPName,
		icon192Name,
		icon512Name,
		iconMaskableName,
		ogName,
		previewLight.png,
		previewLight.avif,
		previewLight.webp,
		previewDark.png,
		previewDark.avif,
		previewDark.webp,
	)
	if err := os.WriteFile(filepath.Join(out, "_headers"), []byte(headers.String()), 0o644); err != nil {
		log.Fatal(err)
	}

	if !*fast {
		writeCloudflareOutput(wasmName)
	}
}

func buildSitemapXML() string {
	var b strings.Builder
	b.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n")
	b.WriteString("<urlset xmlns=\"http://www.sitemaps.org/schemas/sitemap/0.9\" xmlns:xhtml=\"http://www.w3.org/1999/xhtml\">\n")
	for _, p := range sitePages {
		fmt.Fprintf(&b, "  <url>\n")
		fmt.Fprintf(&b, "    <loc>%s%s</loc>\n", siteURL, p.path)
		fmt.Fprintf(&b, "    <lastmod>%s</lastmod>\n", pageLastMod(p.src))
		fmt.Fprintf(&b, "    <xhtml:link rel=\"alternate\" hreflang=\"en\" href=\"%s%s\"/>\n", siteURL, p.enPath)
		fmt.Fprintf(&b, "    <xhtml:link rel=\"alternate\" hreflang=\"zh-Hans\" href=\"%s%s\"/>\n", siteURL, p.zhPath)
		fmt.Fprintf(&b, "    <xhtml:link rel=\"alternate\" hreflang=\"x-default\" href=\"%s%s\"/>\n", siteURL, p.enPath)
		fmt.Fprintf(&b, "  </url>\n")
	}
	b.WriteString("</urlset>\n")
	return b.String()
}

func pageLastMod(src string) string {
	status, err := exec.Command("git", "status", "--porcelain", "--", src).Output()
	if err == nil && len(bytes.TrimSpace(status)) == 0 {
		if out, err := exec.Command("git", "log", "-1", "--format=%cI", "--", src).Output(); err == nil {
			if raw := strings.TrimSpace(string(out)); raw != "" {
				if t, err := time.Parse(time.RFC3339, raw); err == nil {
					return t.UTC().Format(time.RFC3339)
				}
			}
		}
	}
	if info, err := os.Stat(src); err == nil {
		return info.ModTime().UTC().Format(time.RFC3339)
	}
	return time.Now().UTC().Format(time.RFC3339)
}

func shortHash(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:4])
}

func mustRead(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		log.Fatal(err)
	}
	return string(b)
}

// renderIconPNG downsamples the 1024x1024 app icon to size x size (2x Retina
// for the 64px boot spinner) as a lossless PNG source for format encoders.
func renderIconPNG(srcPath string, size int) []byte {
	f, err := os.Open(srcPath)
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	src, err := png.Decode(f)
	if err != nil {
		log.Fatal(err)
	}
	dst := image.NewNRGBA(image.Rect(0, 0, size, size))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Over, nil)
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestCompression}
	if err := enc.Encode(&buf, dst); err != nil {
		log.Fatal(err)
	}
	return buf.Bytes()
}

// renderOpaqueIconPNG crops the solid squircle interior of resources/icon.png
// (removing its transparent drop-shadow margin) and composites it onto an
// opaque background so iOS never fills transparent corners with black.
func renderOpaqueIconPNG(srcPath string, size int, fillRatio float64, bg color.NRGBA) []byte {
	f, err := os.Open(srcPath)
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	src, err := png.Decode(f)
	if err != nil {
		log.Fatal(err)
	}
	b := src.Bounds()
	minX, minY, maxX, maxY := b.Max.X, b.Max.Y, b.Min.X, b.Min.Y
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			_, _, _, a := src.At(x, y).RGBA()
			if a > 0xf000 {
				if x < minX {
					minX = x
				}
				if y < minY {
					minY = y
				}
				if x > maxX {
					maxX = x
				}
				if y > maxY {
					maxY = y
				}
			}
		}
	}
	crop := b
	if minX < maxX && minY < maxY {
		crop = image.Rect(minX, minY, maxX+1, maxY+1)
	}

	dst := image.NewRGBA(image.Rect(0, 0, size, size))
	draw.Draw(dst, dst.Bounds(), image.NewUniform(bg), image.Point{}, draw.Src)

	inner := int(float64(size)*fillRatio + 0.5)
	pad := (size - inner) / 2
	target := image.Rect(pad, pad, pad+inner, pad+inner)
	draw.CatmullRom.Scale(dst, target, src, crop, draw.Over, nil)

	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestCompression}
	if err := enc.Encode(&buf, dst); err != nil {
		log.Fatal(err)
	}
	return buf.Bytes()
}

func optimizePNG(src []byte) []byte {
	best := src
	if pq, err := exec.LookPath("pngquant"); err == nil {
		cmd := exec.Command(pq, "--quality=80-95", "--speed=1", "--strip", "-")
		cmd.Stdin = bytes.NewReader(best)
		if qout, err := cmd.Output(); err == nil && len(qout) > 0 && len(qout) < len(best) {
			best = qout
		}
	}
	if oxi, err := exec.LookPath("oxipng"); err == nil {
		dir, err := os.MkdirTemp("", "lime-png-*")
		if err == nil {
			defer os.RemoveAll(dir)
			tmp := filepath.Join(dir, "img.png")
			if os.WriteFile(tmp, best, 0o600) == nil {
				if exec.Command(oxi, "-o", "4", "--strip", "safe", "-q", tmp).Run() == nil {
					if opt, err := os.ReadFile(tmp); err == nil && len(opt) > 0 && len(opt) < len(best) {
						best = opt
					}
				}
			}
		}
	}
	return best
}

func optimizeJPEG(src []byte) []byte {
	magick, err := exec.LookPath("magick")
	if err != nil {
		return src
	}
	dir, err := os.MkdirTemp("", "lime-jpg-*")
	if err != nil {
		return src
	}
	defer os.RemoveAll(dir)
	inPath := filepath.Join(dir, "in.jpg")
	outPath := filepath.Join(dir, "out.jpg")
	if err := os.WriteFile(inPath, src, 0o600); err != nil {
		return src
	}
	if err := exec.Command(magick, inPath, "-strip", "-interlace", "Plane", "-sampling-factor", "4:2:0", "-quality", "85", outPath).Run(); err != nil {
		return src
	}
	if opt, err := os.ReadFile(outPath); err == nil && len(opt) > 0 && len(opt) < len(src) {
		return opt
	}
	return src
}

func encodeAVIF(pngBytes []byte) []byte {
	magick, err := exec.LookPath("magick")
	if err != nil {
		log.Printf("warning: magick not found; skipping AVIF encoding")
		return nil
	}
	dir, err := os.MkdirTemp("", "lime-avif-*")
	if err != nil {
		log.Printf("warning: AVIF temp dir: %v", err)
		return nil
	}
	defer os.RemoveAll(dir)
	inPath := filepath.Join(dir, "in.png")
	outPath := filepath.Join(dir, "out.avif")
	if err := os.WriteFile(inPath, pngBytes, 0o600); err != nil {
		log.Printf("warning: AVIF input write: %v", err)
		return nil
	}
	if err := exec.Command(magick, inPath, "-strip", "-quality", "65", "-define", "heic:speed=2", outPath).Run(); err != nil {
		log.Printf("warning: magick AVIF encoding failed: %v", err)
		return nil
	}
	b, err := os.ReadFile(outPath)
	if err != nil || len(b) == 0 {
		return nil
	}
	return b
}

func encodeWebP(pngBytes []byte) []byte {
	dir, err := os.MkdirTemp("", "lime-webp-*")
	if err != nil {
		log.Printf("warning: WebP temp dir: %v", err)
		return nil
	}
	defer os.RemoveAll(dir)
	inPath := filepath.Join(dir, "in.png")
	outPath := filepath.Join(dir, "out.webp")
	if err := os.WriteFile(inPath, pngBytes, 0o600); err != nil {
		log.Printf("warning: WebP input write: %v", err)
		return nil
	}
	if magick, err := exec.LookPath("magick"); err == nil {
		if err := exec.Command(magick, inPath, "-strip", "-quality", "85", "-define", "webp:method=6", "-define", "webp:alpha-quality=95", outPath).Run(); err == nil {
			if b, err := os.ReadFile(outPath); err == nil && len(b) > 0 {
				return b
			}
		}
	}
	if cwebp, err := exec.LookPath("cwebp"); err == nil {
		if err := exec.Command(cwebp, "-quiet", "-q", "85", "-m", "6", "-alpha_q", "95", inPath, "-o", outPath).Run(); err == nil {
			if b, err := os.ReadFile(outPath); err == nil && len(b) > 0 {
				return b
			}
		}
	}
	log.Printf("warning: neither magick nor cwebp encoded WebP; skipping WebP")
	return nil
}

type previewAssets struct {
	png  string
	avif string
	webp string
}

func buildPreviewImage(srcPath, prefix string) previewAssets {
	raw, err := os.ReadFile(srcPath)
	if err != nil {
		log.Fatal(err)
	}
	pngBytes := optimizePNG(raw)
	assets := previewAssets{
		png: prefix + "." + shortHash(pngBytes) + ".png",
	}
	if err := os.WriteFile(filepath.Join(out, assets.png), pngBytes, 0o644); err != nil {
		log.Fatal(err)
	}
	if b := encodeAVIF(raw); len(b) > 0 {
		assets.avif = prefix + "." + shortHash(b) + ".avif"
		if err := os.WriteFile(filepath.Join(out, assets.avif), b, 0o644); err != nil {
			log.Fatal(err)
		}
	}
	if b := encodeWebP(raw); len(b) > 0 {
		assets.webp = prefix + "." + shortHash(b) + ".webp"
		if err := os.WriteFile(filepath.Join(out, assets.webp), b, 0o644); err != nil {
			log.Fatal(err)
		}
	}
	return assets
}

func buildOGImage() (name string, width, height int, ok bool) {
	candidates := []struct {
		path string
		ext  string
	}{
		{"website/og.png", ".png"},
		{"website/og.jpg", ".jpg"},
		{"website/og.jpeg", ".jpg"},
	}
	for _, c := range candidates {
		raw, err := os.ReadFile(c.path)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			log.Fatal(err)
		}
		width, height = 1200, 630
		if cfg, _, err := image.DecodeConfig(bytes.NewReader(raw)); err == nil && cfg.Width > 0 && cfg.Height > 0 {
			width, height = cfg.Width, cfg.Height
		}
		var outBytes []byte
		if c.ext == ".png" {
			outBytes = optimizePNG(raw)
		} else {
			outBytes = optimizeJPEG(raw)
		}
		name = "og." + shortHash(outBytes) + c.ext
		if err := os.WriteFile(filepath.Join(out, name), outBytes, 0o644); err != nil {
			log.Fatal(err)
		}
		return name, width, height, true
	}
	log.Printf("note: website/og.png not found; omitting OG image meta tags")
	return "", 0, 0, false
}

func stripBlock(s, start, end string) string {
	i := strings.Index(s, start)
	if i < 0 {
		return s
	}
	j := strings.Index(s[i:], end)
	if j < 0 {
		return s
	}
	endIdx := i + j + len(end)
	if endIdx < len(s) && s[endIdx] == '\n' {
		endIdx++
	}
	return s[:i] + s[endIdx:]
}

func buildDemoJSON() []byte {
	rd := rawDemo{blobIdx: map[string]int{}}
	args := append([]string{"git", "log", "-n" + strconv.Itoa(demoCommits), "--format=%H%x1f%an%x1f%ae%x1f%at%x1f%B%x1e", "--"}, demoFiles...)
	for _, rec := range strings.Split(run(nil, args...), "\x1e") {
		f := strings.Split(strings.TrimLeft(rec, "\n"), "\x1f")
		if len(f) != 5 {
			continue
		}
		at, _ := strconv.ParseInt(f[3], 10, 64)
		rd.commits = append(rd.commits, demoCommit{Hash: f[0], Name: f[1], Email: f[2], Time: at, Body: strings.TrimSpace(f[4]) + "\n"})
	}
	if len(rd.commits) == 0 {
		log.Fatal("no commits of the demo's files")
	}
	for i := range rd.commits {
		rd.commits[i].Tree = rd.tree(rd.commits[i].Hash)
	}
	rd.parent = rd.tree(rd.commits[len(rd.commits)-1].Hash + "^")

	// Encode HEAD blobs in full and older versions of each file as reverse
	// line deltas from the next-newer version.
	d := demo{Commits: make([]demoCommit, len(rd.commits)), Parent: map[string]int{}}
	rawToOut := map[int]int{}
	// First assign full blob indices to HEAD's tree.
	headIdx := map[string]int{}
	for _, p := range demoFiles {
		if old, ok := rd.commits[0].Tree[p]; ok {
			if outIdx, exists := rawToOut[old]; exists {
				headIdx[p] = outIdx
			} else {
				outIdx = len(d.Blobs)
				d.Blobs = append(d.Blobs, rd.blobs[old])
				rawToOut[old] = outIdx
				headIdx[p] = outIdx
			}
		}
	}

	// Track the most recent encoded index per file path as we walk backwards.
	prevForPath := map[string]int{}
	for p, idx := range headIdx {
		prevForPath[p] = idx
	}

	type deltaSpec struct {
		rawIdx  int
		baseOut int
	}
	var pendingDeltas []deltaSpec
	rawToDeltaSlot := map[int]int{}

	encodeTree := func(in map[string]int) map[string]int {
		res := make(map[string]int, len(in))
		for _, p := range demoFiles {
			old, ok := in[p]
			if !ok {
				continue
			}
			if outIdx, exists := rawToOut[old]; exists {
				res[p] = outIdx
				prevForPath[p] = outIdx
				continue
			}
			baseOut, hasBase := prevForPath[p]
			if !hasBase {
				outIdx := len(d.Blobs)
				d.Blobs = append(d.Blobs, rd.blobs[old])
				rawToOut[old] = outIdx
				res[p] = outIdx
				prevForPath[p] = outIdx
				continue
			}
			if slot, exists := rawToDeltaSlot[old]; exists {
				res[p] = -(slot + 1) // temporary negative marker, resolved once len(d.Blobs) is final
				prevForPath[p] = res[p]
				continue
			}
			slot := len(pendingDeltas)
			pendingDeltas = append(pendingDeltas, deltaSpec{rawIdx: old, baseOut: baseOut})
			rawToDeltaSlot[old] = slot
			res[p] = -(slot + 1)
			prevForPath[p] = res[p]
		}
		return res
	}

	for i, c := range rd.commits {
		d.Commits[i] = c
		d.Commits[i].Tree = encodeTree(c.Tree)
	}
	d.Parent = encodeTree(rd.parent)

	baseCount := len(d.Blobs)
	resolveIdx := func(v int) int {
		if v < 0 {
			return baseCount + (-v - 1)
		}
		return v
	}
	for i := range d.Commits {
		for p, v := range d.Commits[i].Tree {
			d.Commits[i].Tree[p] = resolveIdx(v)
		}
	}
	for p, v := range d.Parent {
		d.Parent[p] = resolveIdx(v)
	}

	// Materialize deltas and verify exact round-trip reconstruction of every blob.
	decoded := make([]string, baseCount+len(pendingDeltas))
	copy(decoded, d.Blobs)
	d.Deltas = make([][]any, len(pendingDeltas))
	for slot, sp := range pendingDeltas {
		baseIdx := resolveIdx(sp.baseOut)
		baseText := decoded[baseIdx]
		targetText := rd.blobs[sp.rawIdx]
		ops := lineDelta(baseText, targetText)
		entry := make([]any, 0, len(ops)+1)
		entry = append(entry, baseIdx)
		entry = append(entry, ops...)
		d.Deltas[slot] = entry

		got := applyLineDelta(baseText, ops)
		if got != targetText {
			log.Fatalf("delta round-trip mismatch for slot %d: got len %d, want %d", slot, len(got), len(targetText))
		}
		decoded[baseCount+slot] = got
	}

	b, err := json.Marshal(d)
	if err != nil {
		log.Fatal(err)
	}
	return b
}

// lineDelta computes a compact sequence of copy (>0), skip (<0), and insert
// (string) ops that transform baseText into targetText, using Myers line diff.
func lineDelta(baseText, targetText string) []any {
	a := strings.Split(baseText, "\n")
	b := strings.Split(targetText, "\n")
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		pre++
	}
	post := 0
	for post < len(a)-pre && post < len(b)-pre && a[len(a)-1-post] == b[len(b)-1-post] {
		post++
	}
	var ops []any
	emitCopy := func(n int) {
		if n <= 0 {
			return
		}
		if len(ops) > 0 {
			if prev, ok := ops[len(ops)-1].(int); ok && prev > 0 {
				ops[len(ops)-1] = prev + n
				return
			}
		}
		ops = append(ops, n)
	}
	emitSkip := func(n int) {
		if n <= 0 {
			return
		}
		if len(ops) > 0 {
			if prev, ok := ops[len(ops)-1].(int); ok && prev < 0 {
				ops[len(ops)-1] = prev - n
				return
			}
		}
		ops = append(ops, -n)
	}

	emitCopy(pre)
	A := a[pre : len(a)-post]
	B := b[pre : len(b)-post]
	n, m := len(A), len(B)
	if n > 0 || m > 0 {
		off := n + m + 1
		v := make([]int, 2*off+1)
		var trace [][]int
		found := false
		for d := 0; d <= n+m && !found; d++ {
			snap := make([]int, len(v))
			copy(snap, v)
			trace = append(trace, snap)
			for k := -d; k <= d; k += 2 {
				var x int
				if k == -d || (k != d && v[off+k-1] < v[off+k+1]) {
					x = v[off+k+1]
				} else {
					x = v[off+k-1] + 1
				}
				y := x - k
				for x < n && y < m && A[x] == B[y] {
					x++
					y++
				}
				v[off+k] = x
				if x >= n && y >= m {
					found = true
					break
				}
			}
		}
		type step struct {
			op   byte
			line string
		}
		var rev []step
		x, y := n, m
		for d := len(trace) - 1; d >= 0; d-- {
			t := trace[d]
			k := x - y
			var pk int
			if k == -d || (k != d && t[off+k-1] < t[off+k+1]) {
				pk = k + 1
			} else {
				pk = k - 1
			}
			px := t[off+pk]
			py := px - pk
			for x > px && y > py {
				x--
				y--
				rev = append(rev, step{op: '='})
			}
			if d > 0 {
				if x == px {
					y--
					rev = append(rev, step{op: '+', line: B[y]})
				} else {
					x--
					rev = append(rev, step{op: '-'})
				}
			}
			x, y = px, py
		}
		for i := len(rev) - 1; i >= 0; i-- {
			switch rev[i].op {
			case '=':
				emitCopy(1)
			case '-':
				emitSkip(1)
			case '+':
				ops = append(ops, rev[i].line)
			}
		}
	}
	emitCopy(post)
	return ops
}

func applyLineDelta(baseText string, ops []any) string {
	base := strings.Split(baseText, "\n")
	var out []string
	cur := 0
	for _, op := range ops {
		switch v := op.(type) {
		case int:
			if v > 0 {
				out = append(out, base[cur:cur+v]...)
				cur += v
			} else {
				cur -= v
			}
		case string:
			out = append(out, v)
		}
	}
	return strings.Join(out, "\n")
}

func (d *rawDemo) tree(rev string) map[string]int {
	var in strings.Builder
	for _, p := range demoFiles {
		in.WriteString(rev + ":" + p + "\n")
	}
	r := bufio.NewReader(strings.NewReader(run(strings.NewReader(in.String()), "git", "cat-file", "--batch")))
	tree := map[string]int{}
	for _, p := range demoFiles {
		head, err := r.ReadString('\n')
		if err != nil {
			log.Fatal(err)
		}
		f := strings.Fields(head)
		if len(f) != 3 {
			continue
		}
		size, _ := strconv.Atoi(f[2])
		text := make([]byte, size+1) // and the newline after it
		if _, err := io.ReadFull(r, text); err != nil {
			log.Fatal(err)
		}
		i, ok := d.blobIdx[f[0]]
		if !ok {
			i = len(d.blobs)
			d.blobIdx[f[0]] = i
			d.blobs = append(d.blobs, string(text[:size]))
		}
		tree[p] = i
	}
	return tree
}

func run(stdin io.Reader, args ...string) string {
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Stdin, cmd.Stderr = stdin, os.Stderr
	b, err := cmd.Output()
	if err != nil {
		log.Fatal(err)
	}
	return string(b)
}

func copyFile(from, to string) {
	b, err := os.ReadFile(from)
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(out, to), b, 0o644); err != nil {
		log.Fatal(err)
	}
}

func compressGzip(src []byte) []byte {
	var buf bytes.Buffer
	w, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		log.Fatal(err)
	}
	if _, err := w.Write(src); err != nil {
		log.Fatal(err)
	}
	if err := w.Close(); err != nil {
		log.Fatal(err)
	}
	return buf.Bytes()
}

func compressBrotli(src []byte) []byte {
	br, err := exec.LookPath("brotli")
	if err != nil {
		log.Printf("warning: brotli not found; skipping .wasm.br precompression")
		return nil
	}
	cmd := exec.Command(br, "-q", "11", "-c")
	cmd.Stdin = bytes.NewReader(src)
	cmd.Stderr = os.Stderr
	b, err := cmd.Output()
	if err != nil {
		log.Fatal(err)
	}
	return b
}

// writeCloudflareOutput emits Build Output Specification v1 files under
// .cloudflare/output/v1 so cf deploy --prebuilt uploads the precompressed
// .wasm.br/.wasm.gz assets (staying well under the 25 MiB asset limit) and
// serves them with Content-Encoding via website/worker.js.
func writeCloudflareOutput(wasmName string) {
	cfRoot := filepath.Join(".cloudflare", "output", "v1")
	workerDir := filepath.Join(cfRoot, "workers", "default")
	bundleDir := filepath.Join(workerDir, "bundle")
	assetsDir := filepath.Join(workerDir, "assets")

	if err := os.RemoveAll(cfRoot); err != nil {
		log.Fatal(err)
	}
	for _, dir := range []string{bundleDir, assetsDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			log.Fatal(err)
		}
	}

	rootCfg := map[string]any{
		"producer":     map[string]string{"name": "lime-site", "version": "1.0.0"},
		"buildContext": map[string]any{"isPreview": false},
	}
	writeJSONFile(filepath.Join(cfRoot, "config.json"), rootCfg)

	workerCfg := map[string]any{
		"name":              "lime",
		"compatibilityDate": "2026-11-24",
		"domains":           []string{"lime.xingkaixin.me"},
		"workersDev":        false,
		"env": map[string]any{
			"ASSETS": map[string]string{"type": "assets"},
		},
		"assets": map[string]any{
			"runWorkerFirst": []string{"/lime.*.wasm"},
		},
		"manifest": map[string]any{
			"type":       "complete",
			"mainModule": "index.mjs",
			"modules": map[string]any{
				"index.mjs": map[string]string{"type": "esm"},
			},
		},
	}
	writeJSONFile(filepath.Join(workerDir, "worker.config.json"), workerCfg)

	workerSrc := mustRead("website/worker.js")
	if err := os.WriteFile(filepath.Join(bundleDir, "index.mjs"), []byte(workerSrc), 0o644); err != nil {
		log.Fatal(err)
	}

	// Copy build/site into assets/, omitting the uncompressed .wasm which can
	// exceed Cloudflare's 25 MiB per-file limit; the Worker serves .br / .gz.
	if err := filepath.WalkDir(out, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(out, p)
		if err != nil {
			return err
		}
		if rel == "." || rel == wasmName {
			return nil
		}
		dst := filepath.Join(assetsDir, rel)
		if d.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, b, 0o644)
	}); err != nil {
		log.Fatal(err)
	}
}

func writeJSONFile(path string, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		log.Fatal(err)
	}
}
