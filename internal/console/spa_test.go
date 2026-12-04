package console

import (
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/go-chi/chi/v5"
	"github.com/rs/zerolog"
)

func builtDist() fstest.MapFS {
	return fstest.MapFS{
		"index.html": &fstest.MapFile{
			Data: []byte("<!doctype html><div id=\"root\"></div>"),
		},
		"assets/index-abc123.js": &fstest.MapFile{
			Data: []byte("console.log(\"starport\")"),
		},
		"docs/index.html": &fstest.MapFile{
			Data: []byte("<!doctype html><h1>Starport documentation</h1>"),
		},
		"docs/start/index.html": &fstest.MapFile{
			Data: []byte("<!doctype html><h1>Start</h1>"),
		},
		"docs/start/keys-and-roles/index.html": &fstest.MapFile{
			Data: []byte("<!doctype html><h1>Keys and roles</h1>"),
		},
		"docs/manifest.json": &fstest.MapFile{
			Data: []byte(`{"starport_release":"dev"}`),
		},
		"docs/search-index.json": &fstest.MapFile{Data: []byte(`{}`)},
		"docs/search-index.js":   &fstest.MapFile{Data: []byte(`window.__STARPORT_DOCS_SEARCH__ = "{}";`)},
		"docs/assets/docs-abc123.css": &fstest.MapFile{
			Data: []byte("body{}"),
		},
	}
}

func serve(router http.Handler, path string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodGet, path, nil)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	return recorder
}

func newSPARouter(t *testing.T, dist fstest.MapFS) *chi.Mux {
	t.Helper()
	logger := zerolog.Nop()
	handler := NewSPAHandlerFS(&logger, dist)
	router := chi.NewRouter()
	handler.Register(router)
	return router
}

func TestSPAHandlerServesIndexForEveryPagePath(t *testing.T) {
	router := newSPARouter(t, builtDist())
	for _, path := range []string{
		"/", "/accounts", "/auth", "/chat", "/documents",
		"/files", "/jobs", "/keys", "/models", "/presets", "/providers",
		"/settings", "/usage",
	} {
		request := httptest.NewRequest(http.MethodGet, path, nil)
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)

		if recorder.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want %d", path, recorder.Code, http.StatusOK)
		}
		body, _ := io.ReadAll(recorder.Body)
		if !strings.Contains(string(body), "id=\"root\"") {
			t.Fatalf("GET %s did not serve the SPA index", path)
		}
		if cache := recorder.Header().Get("Cache-Control"); cache != "no-cache" {
			t.Fatalf("GET %s Cache-Control = %q, want no-cache", path, cache)
		}
		if csp := recorder.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'self'") {
			t.Fatalf("GET %s is missing the same-origin CSP", path)
		}
	}
}

func TestSPAHandlerServesIndexForNestedPagePaths(t *testing.T) {
	// Model detail paths carry an encoded slash in the id segment.
	paths := []string{
		"/providers/groq",
		"/models/meta%2Fllama-3.1-8b-instruct",
		"/authors",
		"/authors/openai",
	}
	for _, path := range paths {
		router := newSPARouter(t, builtDist())
		request := httptest.NewRequest(http.MethodGet, path, nil)
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)

		if recorder.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want %d", path, recorder.Code, http.StatusOK)
		}
		body, _ := io.ReadAll(recorder.Body)
		if !strings.Contains(string(body), "id=\"root\"") {
			t.Fatalf("GET %s did not serve the SPA index", path)
		}
	}
}

// TestSPAPagePathsCoverClientRoutes derives the page paths from the
// console route files and requires spaPagePaths to match them exactly.
// A route missing from the allowlist breaks only direct loads and
// reloads — client-side navigation still works — so the gap does not
// show up in normal console use.
func TestSPAPagePathsCoverClientRoutes(t *testing.T) {
	routesDir := filepath.Join("..", "..", "console", "src", "routes")
	entries, err := os.ReadDir(routesDir)
	if err != nil {
		t.Skipf("console route sources unavailable: %v", err)
	}
	want := map[string]bool{}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".tsx") ||
			strings.Contains(name, ".test.") ||
			strings.HasPrefix(name, "__") {
			continue
		}
		name = strings.TrimSuffix(name, ".tsx")
		if name == "index" {
			want["/"] = true
			continue
		}
		// TanStack Router file names: dots nest path segments, a
		// trailing underscore detaches a segment from its layout, and a
		// $param segment is a wildcard to the server.
		segments := strings.Split(name, ".")
		for i, segment := range segments {
			segment = strings.TrimSuffix(segment, "_")
			if strings.HasPrefix(segment, "$") {
				segment = "*"
			}
			segments[i] = segment
		}
		want["/"+strings.Join(segments, "/")] = true
	}
	registered := map[string]bool{}
	for _, path := range spaPagePaths {
		registered[path] = true
	}
	for path := range want {
		if !registered[path] {
			t.Errorf("client route %s is missing from spaPagePaths; a direct load of it gets the API 404", path)
		}
	}
	for path := range registered {
		if !want[path] {
			t.Errorf("spaPagePaths lists %s but no console route file serves it", path)
		}
	}
}

func TestSPAHandlerServesHashedAssetsImmutable(t *testing.T) {
	router := newSPARouter(t, builtDist())
	request := httptest.NewRequest(http.MethodGet, "/assets/index-abc123.js", nil)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("asset status = %d, want %d", recorder.Code, http.StatusOK)
	}
	cache := recorder.Header().Get("Cache-Control")
	if !strings.Contains(cache, "immutable") {
		t.Fatalf("asset Cache-Control = %q, want immutable", cache)
	}
}

func TestSPAHandlerRejectsMissingAndTraversalAssets(t *testing.T) {
	router := newSPARouter(t, builtDist())
	for _, path := range []string{"/assets/missing.js", "/assets/../index.html"} {
		request := httptest.NewRequest(http.MethodGet, path, nil)
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		if recorder.Code == http.StatusOK {
			t.Fatalf("GET %s status = 200, want a non-200 rejection", path)
		}
	}
}

func TestSPAHandlerServesDocsPages(t *testing.T) {
	router := newSPARouter(t, builtDist())
	for path, want := range map[string]string{
		"/docs/":                      "Starport documentation",
		"/docs/start/":                "<h1>Start</h1>",
		"/docs/start/keys-and-roles/": "<h1>Keys and roles</h1>",
	} {
		recorder := serve(router, path)
		if recorder.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want %d", path, recorder.Code, http.StatusOK)
		}
		if body := recorder.Body.String(); !strings.Contains(body, want) {
			t.Fatalf("GET %s body = %q, want it to contain %q", path, body, want)
		}
		if strings.Contains(recorder.Body.String(), "id=\"root\"") {
			t.Fatalf("GET %s served the SPA shell, want the static page", path)
		}
		if got := recorder.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
			t.Fatalf("GET %s Content-Type = %q, want text/html", path, got)
		}
		if cache := recorder.Header().Get("Cache-Control"); cache != "no-cache" {
			t.Fatalf("GET %s Cache-Control = %q, want no-cache", path, cache)
		}
		if csp := recorder.Header().Get("Content-Security-Policy"); csp != spaContentSecurityPolicy {
			t.Fatalf("GET %s CSP = %q, want the console CSP", path, csp)
		}
	}
}

func TestSPAHandlerServesDocsDataNoCacheAndAssetsImmutable(t *testing.T) {
	router := newSPARouter(t, builtDist())
	for path, wantCache := range map[string]string{
		"/docs/manifest.json":          "no-cache",
		"/docs/search-index.json":      "no-cache",
		"/docs/search-index.js":        "no-cache",
		"/docs/assets/docs-abc123.css": "public, max-age=31536000, immutable",
	} {
		recorder := serve(router, path)
		if recorder.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want %d", path, recorder.Code, http.StatusOK)
		}
		if cache := recorder.Header().Get("Cache-Control"); cache != wantCache {
			t.Fatalf("GET %s Cache-Control = %q, want %q", path, cache, wantCache)
		}
	}
}

func TestSPAHandlerRedirectsDocsDirectories(t *testing.T) {
	router := newSPARouter(t, builtDist())
	for path, wantLocation := range map[string]string{
		"/docs":               "/docs/",
		"/docs?q=health":      "/docs/?q=health",
		"/docs/start":         "/docs/start/",
		"/docs/start?q=roles": "/docs/start/?q=roles",
	} {
		recorder := serve(router, path)
		if recorder.Code != http.StatusMovedPermanently {
			t.Fatalf("GET %s status = %d, want %d", path, recorder.Code, http.StatusMovedPermanently)
		}
		if location := recorder.Header().Get("Location"); location != wantLocation {
			t.Fatalf("GET %s Location = %q, want %q", path, location, wantLocation)
		}
	}
}

// TestSPAHandlerDocsRedirectsStayOnThisOrigin proves that a docs directory
// redirect cannot send a browser to another origin. The target is built from
// a path that names a directory in the embedded site, so a hostile request
// path either fails the lookup or yields a same-origin path under /docs/. The
// query string can only follow the path.
func TestSPAHandlerDocsRedirectsStayOnThisOrigin(t *testing.T) {
	router := newSPARouter(t, builtDist())
	redirects := 0
	for _, target := range []string{
		"/docs//evil.example/",
		"/docs//evil.example",
		"/docs/%2F%2Fevil.example",
		"/docs/%2F%2Fevil.example/",
		"/docs/%5Cevil.example",
		"/docs/\\evil.example",
		"/docs/start/%2E%2E/%2E%2E/%2F%2Fevil.example",
		"/docs/https:%2F%2Fevil.example",
		"/docs/start?next=//evil.example",
		"/docs/start?next=https://evil.example/",
		"/docs?next=//evil.example",
	} {
		recorder := serve(router, target)
		if recorder.Code < 300 || recorder.Code > 399 {
			continue
		}
		redirects++
		location := recorder.Header().Get("Location")
		parsed, err := url.Parse(location)
		if err != nil {
			t.Fatalf("GET %s Location = %q does not parse: %v", target, location, err)
		}
		if parsed.Scheme != "" || parsed.Host != "" || parsed.User != nil {
			t.Fatalf("GET %s Location = %q leaves this origin", target, location)
		}
		if !strings.HasPrefix(location, "/docs/") || strings.HasPrefix(location, "//") ||
			strings.Contains(parsed.Path, "\\") {
			t.Fatalf("GET %s Location = %q, want a path under /docs/", target, location)
		}
	}
	// The query cases redirect, so the checks above ran on real targets.
	if redirects == 0 {
		t.Fatal("no hostile request produced a redirect, so the test proved nothing")
	}
}

func TestSPAHandlerRejectsMissingAndTraversalDocs(t *testing.T) {
	router := newSPARouter(t, builtDist())
	for _, path := range []string{
		"/docs/missing/",
		"/docs/start/missing",
		"/docs/assets/missing.css",
		"/docs/../index.html",
		"/docs/start/../../index.html",
		"/docs//start/",
	} {
		recorder := serve(router, path)
		if recorder.Code != http.StatusNotFound {
			t.Fatalf("GET %s status = %d, want %d", path, recorder.Code, http.StatusNotFound)
		}
	}
}

func TestSPAHandlerWithoutDocsServesNotice(t *testing.T) {
	dist := builtDist()
	for name := range dist {
		if strings.HasPrefix(name, "docs/") {
			delete(dist, name)
		}
	}
	router := newSPARouter(t, dist)
	recorder := serve(router, "/docs/")
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusServiceUnavailable)
	}
	if body := recorder.Body.String(); !strings.Contains(body, "documentation was not built") {
		t.Fatalf("body %q does not explain the missing documentation build", body)
	}
	// The console itself still serves.
	if recorder := serve(router, "/"); recorder.Code != http.StatusOK {
		t.Fatalf("GET / status = %d, want %d", recorder.Code, http.StatusOK)
	}
}

func TestSPAHandlerWithoutBuildServesNotice(t *testing.T) {
	router := newSPARouter(t, fstest.MapFS{
		".gitkeep": &fstest.MapFile{Data: []byte("")},
	})
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusServiceUnavailable)
	}
	body, _ := io.ReadAll(recorder.Body)
	if !strings.Contains(string(body), "not built") {
		t.Fatalf("body %q does not explain the missing build", string(body))
	}
}

func TestNewSPAHandlerUsesEmbeddedDist(t *testing.T) {
	logger := zerolog.Nop()
	handler, err := NewSPAHandler(&logger)
	if err != nil {
		t.Fatalf("NewSPAHandler error: %v", err)
	}
	// The embedded dist may or may not contain a build in this checkout;
	// the handler must exist either way and report the state coherently.
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	recorder := httptest.NewRecorder()
	router := chi.NewRouter()
	handler.Register(router)
	router.ServeHTTP(recorder, request)
	if handler.Built() && recorder.Code != http.StatusOK {
		t.Fatalf("built handler status = %d, want 200", recorder.Code)
	}
	if !handler.Built() && recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("unbuilt handler status = %d, want 503", recorder.Code)
	}
}

// scriptTag matches the opening tag of every script element.
var scriptTag = regexp.MustCompile(`(?is)<script\b[^>]*>`)

// inlineScripts returns each script opening tag that has no src, which is
// an inline script the console's script-src 'self' policy refuses.
func inlineScripts(page string) []string {
	var inline []string
	for _, tag := range scriptTag.FindAllString(page, -1) {
		if !regexp.MustCompile(`(?i)\ssrc\s*=`).MatchString(tag) {
			inline = append(inline, tag)
		}
	}
	return inline
}

// TestBuiltIndexHasNoInlineScript holds the claim in spaContentSecurityPolicy:
// script-src 'self' with no nonce and no hash works only while no page the
// handler serves carries an inline script. The source index.html is checked
// in every checkout. Each built page is checked when this checkout built the
// console (`pnpm -C console build`); without a build that part skips.
func TestBuiltIndexHasNoInlineScript(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("..", "..", "console", "index.html"))
	if err != nil {
		t.Fatalf("read console/index.html: %v", err)
	}
	if inline := inlineScripts(string(source)); len(inline) > 0 {
		t.Fatalf("console/index.html has inline scripts %q; load them from console/public", inline)
	}
	if !strings.Contains(string(source), `src="/`+themeBootPath+`"`) {
		t.Fatalf("console/index.html does not load /%s", themeBootPath)
	}

	dist, err := fs.Sub(distFiles, "dist")
	if err != nil {
		t.Fatalf("dist: %v", err)
	}
	if _, err := fs.Stat(dist, "index.html"); err != nil {
		t.Skip("the console is not built in this checkout; the source check ran")
	}
	pages := 0
	err = fs.WalkDir(dist, ".", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() || !strings.HasSuffix(name, ".html") {
			return walkErr
		}
		data, err := fs.ReadFile(dist, name)
		if err != nil {
			return err
		}
		pages++
		if inline := inlineScripts(string(data)); len(inline) > 0 {
			t.Errorf("built %s has inline scripts %q", name, inline)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk dist: %v", err)
	}
	if _, err := fs.Stat(dist, themeBootPath); err != nil {
		t.Errorf("the build has no %s: %v", themeBootPath, err)
	}
	t.Logf("checked %d built pages", pages)
}

func TestInlineScriptsFindsOnlyScriptsWithoutSrc(t *testing.T) {
	page := `<script>boot()</script><script src="/theme-boot.js"></script>` +
		`<script type="module" src="/assets/a.js"></script><SCRIPT type="text/javascript">x()</SCRIPT>`
	inline := inlineScripts(page)
	if len(inline) != 2 {
		t.Fatalf("inline = %q, want the two scripts without src", inline)
	}
}

var linkTag = regexp.MustCompile(`(?i)<link\b[^>]*>`)
var linkAttr = regexp.MustCompile(`(?i)\b(rel|href)="([^"]*)"`)

// iconHrefs returns the href of each <link rel="icon"> in a page.
func iconHrefs(page string) []string {
	var hrefs []string
	for _, tag := range linkTag.FindAllString(page, -1) {
		attrs := map[string]string{}
		for _, match := range linkAttr.FindAllStringSubmatch(tag, -1) {
			attrs[strings.ToLower(match[1])] = match[2]
		}
		if attrs["rel"] == "icon" {
			hrefs = append(hrefs, attrs["href"])
		}
	}
	return hrefs
}

// TestBuiltDocsDeclareTheConsoleIcon holds the docs site to the console's
// one icon. A page that declares none makes the browser ask for
// /favicon.ico, which the gateway does not serve, and the console then logs
// a 404 on every first docs visit. Each built docs page must link one icon
// inside the docs tree, so the pages also work from a directory on disk, and
// that file must be console/src/favicon.svg. Without a build the test skips.
func TestBuiltDocsDeclareTheConsoleIcon(t *testing.T) {
	want, err := os.ReadFile(filepath.Join("..", "..", "console", "src", "favicon.svg"))
	if err != nil {
		t.Fatalf("read console/src/favicon.svg: %v", err)
	}
	docs, err := fs.Sub(distFiles, "dist/"+docsDir)
	if err != nil {
		t.Fatalf("docs: %v", err)
	}
	if _, err := fs.Stat(docs, "index.html"); err != nil {
		t.Skip("the docs are not built in this checkout")
	}
	pages := 0
	err = fs.WalkDir(docs, ".", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() || !strings.HasSuffix(name, ".html") {
			return walkErr
		}
		data, err := fs.ReadFile(docs, name)
		if err != nil {
			return err
		}
		pages++
		hrefs := iconHrefs(string(data))
		if len(hrefs) != 1 {
			t.Errorf("built docs page %s declares %d icons, want 1", name, len(hrefs))
			return nil
		}
		target := path.Join(path.Dir(name), hrefs[0])
		icon, err := fs.ReadFile(docs, target)
		if err != nil {
			t.Errorf("built docs page %s links icon %q, which the build does not hold: %v", name, hrefs[0], err)
			return nil
		}
		if string(icon) != string(want) {
			t.Errorf("built docs page %s links icon %s, which is not console/src/favicon.svg", name, target)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk docs: %v", err)
	}
	t.Logf("checked %d built docs pages", pages)
}

func TestIconHrefsFindsOnlyIconLinks(t *testing.T) {
	page := `<link rel="stylesheet" href="assets/a.css"/><link rel="icon" type="image/svg+xml" href="../assets/favicon-1.svg"/>` +
		`<LINK HREF="x.svg" REL="icon">`
	got := iconHrefs(page)
	if len(got) != 2 || got[0] != "../assets/favicon-1.svg" || got[1] != "x.svg" {
		t.Fatalf("iconHrefs = %q, want the two icon hrefs", got)
	}
}

func TestSPAHandlerServesTheThemeBootstrapUncached(t *testing.T) {
	dist := builtDist()
	dist[themeBootPath] = &fstest.MapFile{Data: []byte(`document.documentElement.dataset.theme = "dark";`)}
	router := newSPARouter(t, dist)

	recorder := serve(router, "/"+themeBootPath)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", recorder.Code)
	}
	if got := recorder.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/javascript") {
		t.Fatalf("Content-Type = %q, want text/javascript", got)
	}
	if got := recorder.Header().Get("Cache-Control"); got != "no-cache" {
		t.Fatalf("Cache-Control = %q, want no-cache", got)
	}
	if !strings.Contains(recorder.Body.String(), "dataset.theme") {
		t.Fatalf("body %q is not the bootstrap", recorder.Body.String())
	}

	missing := serve(newSPARouter(t, builtDist()), "/"+themeBootPath)
	if missing.Code != http.StatusNotFound {
		t.Fatalf("a build without the bootstrap: status = %d, want 404", missing.Code)
	}
}

func TestSPAFallbackServesTheShellForAnUnknownPage(t *testing.T) {
	logger := zerolog.Nop()
	handler := NewSPAHandlerFS(&logger, builtDist())

	for _, page := range []string{"/no-such-page", "/keys/x/y", "/models/openai/gpt-x/extra"} {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			recorder := httptest.NewRecorder()
			if !handler.Fallback(recorder, httptest.NewRequest(method, page, nil)) {
				t.Fatalf("%s %s: Fallback declined a page path", method, page)
			}
			if recorder.Code != http.StatusOK {
				t.Fatalf("%s %s: status = %d, want 200", method, page, recorder.Code)
			}
			if got := recorder.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/html") {
				t.Fatalf("%s %s: Content-Type = %q, want text/html", method, page, got)
			}
		}
	}
}

func TestSPAFallbackDeclinesFilesAssetsDocsAndWrites(t *testing.T) {
	logger := zerolog.Nop()
	handler := NewSPAHandlerFS(&logger, builtDist())

	declined := []*http.Request{
		httptest.NewRequest(http.MethodGet, "/favicon.ico", nil),
		httptest.NewRequest(http.MethodGet, "/robots.txt", nil),
		httptest.NewRequest(http.MethodGet, "/keys/export.csv", nil),
		httptest.NewRequest(http.MethodGet, "/assets", nil),
		httptest.NewRequest(http.MethodGet, "/assets/x", nil),
		httptest.NewRequest(http.MethodGet, "/docs/x", nil),
		httptest.NewRequest(http.MethodPost, "/no-such-page", nil),
		httptest.NewRequest(http.MethodDelete, "/no-such-page", nil),
	}
	for _, request := range declined {
		recorder := httptest.NewRecorder()
		if handler.Fallback(recorder, request) {
			t.Fatalf("%s %s: Fallback served the shell", request.Method, request.URL.Path)
		}
		if recorder.Body.Len() != 0 || len(recorder.Header()) != 0 {
			t.Fatalf("%s %s: a declined request wrote a response", request.Method, request.URL.Path)
		}
	}

	unbuilt := NewSPAHandlerFS(&logger, fstest.MapFS{".gitkeep": &fstest.MapFile{}})
	if unbuilt.Fallback(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/no-such-page", nil)) {
		t.Fatal("an unbuilt console served a shell it does not have")
	}
}
