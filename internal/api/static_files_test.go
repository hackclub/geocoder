package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/hackclub/geocoder/internal/cache"
	"github.com/hackclub/geocoder/internal/geocoding"
	"github.com/hackclub/geocoder/internal/geoip"
	"github.com/hackclub/geocoder/internal/models"
)

// fetchFromRepoRoot invokes handler from the repository root, the way the
// running server does, and returns the recorded response.
func fetchFromRepoRoot(t *testing.T, path string, handler func(*Handlers) http.HandlerFunc) *httptest.ResponseRecorder {
	t.Helper()

	origWD, err := os.Getwd()
	if err != nil {
		t.Fatalf("Failed to determine working directory: %v", err)
	}
	if err := os.Chdir("../.."); err != nil {
		t.Fatalf("Failed to change to repository root: %v", err)
	}
	defer func() {
		if err := os.Chdir(origWD); err != nil {
			t.Fatalf("Failed to restore working directory: %v", err)
		}
	}()

	db := &mockDB{}
	handlers := NewHandlers(db, geocoding.NewClient(""), geoip.NewClient(""), cache.NewService(db, 1000, 1000))

	req := httptest.NewRequest("GET", path, nil)
	w := httptest.NewRecorder()
	handler(handlers)(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("Expected status 200 for %s, got %d", path, w.Code)
	}
	if cc := w.Header().Get("Cache-Control"); cc == "" {
		t.Errorf("Expected a Cache-Control header on %s", path)
	}

	return w
}

func TestRobotsTxtEndpoint(t *testing.T) {
	w := fetchFromRepoRoot(t, "/robots.txt", func(h *Handlers) http.HandlerFunc { return h.HandleRobotsTxt })

	if ct := w.Header().Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Errorf("Expected Content-Type text/plain; charset=utf-8, got %q", ct)
	}

	// Robots Exclusion Protocol (RFC 9309): comment lines start with '#', and
	// every rule is "field: value" inside a group introduced by a user-agent line.
	knownFields := map[string]bool{"user-agent": true, "allow": true, "disallow": true, "sitemap": true, "crawl-delay": true}
	sawUserAgent := false
	rules := map[string][]string{}

	// ordered holds allow/disallow rules in file order, so we can also evaluate
	// them the way a first-match-wins parser would.
	type rule struct {
		allow bool
		path  string
	}
	var ordered []rule

	for i, line := range strings.Split(w.Body.String(), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		field, value, ok := strings.Cut(line, ":")
		if !ok {
			t.Errorf("robots.txt line %d is not a %q record: %q", i+1, "field: value", line)
			continue
		}
		field = strings.ToLower(strings.TrimSpace(field))
		value = strings.TrimSpace(value)

		if !knownFields[field] {
			t.Errorf("robots.txt line %d uses unknown field %q", i+1, field)
			continue
		}
		if field == "user-agent" {
			sawUserAgent = true
		} else if !sawUserAgent {
			t.Errorf("robots.txt line %d has a %q rule before any user-agent line", i+1, field)
		}
		if value == "" {
			t.Errorf("robots.txt line %d has an empty value for %q", i+1, field)
		}
		rules[field] = append(rules[field], value)
		if field == "allow" || field == "disallow" {
			ordered = append(ordered, rule{allow: field == "allow", path: value})
		}
	}

	if !sawUserAgent {
		t.Fatal("robots.txt has no User-agent line")
	}
	if !contains(rules["user-agent"], "*") {
		t.Errorf("Expected a wildcard user-agent group, got %v", rules["user-agent"])
	}
	if !contains(rules["allow"], "/") {
		t.Error("robots.txt should allow the homepage so agents can read the docs and its JSON-LD")
	}
	// Authenticated and per-request paths carry nothing worth crawling.
	for _, blocked := range []string{"/admin", "/v1/"} {
		if !contains(rules["disallow"], blocked) {
			t.Errorf("Expected robots.txt to disallow %q, got %v", blocked, rules["disallow"])
		}
	}
	// RFC 9309 parsers take the longest matching rule, but older parsers take
	// whichever rule appears first. Evaluate under first-match-wins too: a
	// leading "Allow: /" silently masks every Disallow beneath it for those.
	firstMatchAllows := func(path string) bool {
		for _, r := range ordered {
			if strings.HasPrefix(path, r.path) {
				return r.allow
			}
		}
		return true // nothing matched, so crawling is permitted
	}

	for path, wantAllowed := range map[string]bool{
		"/":             true,
		"/llms.txt":     true,
		"/openapi.json": true,
		"/robots.txt":   true,
		"/health":       true,
		"/admin":        false,
		"/v1/geocode":   false,
	} {
		if got := firstMatchAllows(path); got != wantAllowed {
			t.Errorf("A first-match-wins robots.txt parser would %s %q; expected the opposite. "+
				"List Disallow rules before any blanket Allow.",
				map[bool]string{true: "allow", false: "block"}[got], path)
		}
	}
}

func TestLLMsTxtEndpoint(t *testing.T) {
	w := fetchFromRepoRoot(t, "/llms.txt", func(h *Handlers) http.HandlerFunc { return h.HandleLLMsTxt })

	if ct := w.Header().Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Errorf("Expected Content-Type text/plain; charset=utf-8, got %q", ct)
	}

	lines := strings.Split(strings.TrimRight(w.Body.String(), "\n"), "\n")

	// llmstxt.org: an H1 with the project name comes first, then an optional
	// blockquote summary, then free prose, then H2 sections of link lists.
	if !strings.HasPrefix(lines[0], "# ") {
		t.Fatalf("llms.txt must open with an H1 project name, got %q", lines[0])
	}
	if name := strings.TrimSpace(strings.TrimPrefix(lines[0], "# ")); name != "Hack Club Geocoder" {
		t.Errorf("Expected H1 %q, got %q", "Hack Club Geocoder", name)
	}

	blockquote := ""
	h1Count, h2Count := 0, 0
	var sections []string
	linkRE := regexp.MustCompile(`^- \[[^\]]+\]\([^)]+\)`)
	currentSection := ""

	for i, line := range lines {
		switch {
		case strings.HasPrefix(line, "# "):
			h1Count++
			if i != 0 {
				t.Errorf("llms.txt line %d: only the first line may be an H1", i+1)
			}
		case strings.HasPrefix(line, "## "):
			h2Count++
			currentSection = strings.TrimSpace(strings.TrimPrefix(line, "## "))
			sections = append(sections, currentSection)
		case strings.HasPrefix(line, "###"):
			t.Errorf("llms.txt line %d: the format uses only H1 and H2 headings", i+1)
		case strings.HasPrefix(line, ">"):
			if blockquote == "" {
				blockquote = strings.TrimSpace(strings.TrimPrefix(line, ">"))
			}
			if i != 2 {
				t.Errorf("llms.txt line %d: the blockquote summary belongs directly under the H1", i+1)
			}
		case currentSection != "" && strings.TrimSpace(line) != "":
			// Inside an H2 section every non-blank line must be a link list item.
			if !linkRE.MatchString(line) {
				t.Errorf("llms.txt line %d in section %q is not a markdown link list item: %q", i+1, currentSection, line)
			}
		}
	}

	if h1Count != 1 {
		t.Errorf("Expected exactly one H1, got %d", h1Count)
	}
	if blockquote == "" {
		t.Error("llms.txt is missing the blockquote summary under the H1")
	}
	if h2Count == 0 {
		t.Error("llms.txt has no H2 link sections")
	}

	body := w.Body.String()
	for _, want := range []string{"/v1/geocode", "/v1/geocode_structured", "/v1/reverse_geocode", "/v1/geoip", "/health"} {
		if !strings.Contains(body, want) {
			t.Errorf("llms.txt does not mention the %s endpoint", want)
		}
	}
	if !strings.Contains(body, "openapi.json") {
		t.Error("llms.txt should point agents at the OpenAPI specification")
	}
}

func loadOpenAPISpec(t *testing.T) map[string]interface{} {
	t.Helper()

	w := fetchFromRepoRoot(t, "/openapi.json", func(h *Handlers) http.HandlerFunc { return h.HandleOpenAPISpec })

	if ct := w.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Expected Content-Type application/json, got %q", ct)
	}

	var spec map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &spec); err != nil {
		t.Fatalf("openapi.json is not valid JSON: %v", err)
	}
	return spec
}

func TestOpenAPISpecEndpoint(t *testing.T) {
	spec := loadOpenAPISpec(t)

	version, _ := spec["openapi"].(string)
	if !strings.HasPrefix(version, "3.1") {
		t.Errorf("Expected an OpenAPI 3.1 document, got version %q", version)
	}

	info, ok := spec["info"].(map[string]interface{})
	if !ok {
		t.Fatal("openapi.json is missing the required info object")
	}
	for _, field := range []string{"title", "version", "description"} {
		if s, _ := info[field].(string); strings.TrimSpace(s) == "" {
			t.Errorf("openapi.json info is missing %q", field)
		}
	}

	servers, ok := spec["servers"].([]interface{})
	if !ok || len(servers) == 0 {
		t.Fatal("openapi.json is missing a servers entry, so agents cannot resolve the base URL")
	}
	server := servers[0].(map[string]interface{})
	if url, _ := server["url"].(string); url != "https://geocoder.hackclub.com" {
		t.Errorf("Expected server url https://geocoder.hackclub.com, got %q", url)
	}

	// The API authenticates with a "key" query parameter, not a header.
	components, _ := spec["components"].(map[string]interface{})
	schemes, ok := components["securitySchemes"].(map[string]interface{})
	if !ok {
		t.Fatal("openapi.json declares no securitySchemes")
	}
	scheme, ok := schemes["ApiKeyQuery"].(map[string]interface{})
	if !ok {
		t.Fatal("openapi.json is missing the ApiKeyQuery security scheme")
	}
	if scheme["type"] != "apiKey" || scheme["in"] != "query" || scheme["name"] != "key" {
		t.Errorf("Expected an apiKey-in-query scheme named \"key\", got %v", scheme)
	}

	paths, ok := spec["paths"].(map[string]interface{})
	if !ok {
		t.Fatal("openapi.json has no paths")
	}
	for _, want := range []string{"/v1/geocode", "/v1/geocode_structured", "/v1/reverse_geocode", "/v1/geoip", "/health"} {
		if _, ok := paths[want]; !ok {
			t.Errorf("openapi.json does not document the %s endpoint", want)
		}
	}

	operationIDs := map[string]bool{}
	for path, item := range paths {
		operations := item.(map[string]interface{})
		get, ok := operations["get"].(map[string]interface{})
		if !ok {
			t.Errorf("%s: every documented endpoint is a GET", path)
			continue
		}

		id, _ := get["operationId"].(string)
		if id == "" {
			t.Errorf("%s: missing operationId, which agents use to name the call", path)
		} else if operationIDs[id] {
			t.Errorf("%s: duplicate operationId %q", path, id)
		}
		operationIDs[id] = true

		if s, _ := get["summary"].(string); s == "" {
			t.Errorf("%s: missing summary", path)
		}

		responses, ok := get["responses"].(map[string]interface{})
		if !ok || len(responses) == 0 {
			t.Errorf("%s: no documented responses", path)
			continue
		}
		if _, ok := responses["200"]; !ok {
			t.Errorf("%s: no documented 200 response", path)
		}

		// Authenticated endpoints must document the failure modes a caller hits.
		if strings.HasPrefix(path, "/v1/") {
			for _, code := range []string{"400", "401", "429", "502"} {
				if _, ok := responses[code]; !ok {
					t.Errorf("%s: missing documented %s response", path, code)
				}
			}
		}
	}

	// Every internal $ref must resolve, or tooling breaks on load.
	var checkRefs func(node interface{}, where string)
	checkRefs = func(node interface{}, where string) {
		switch v := node.(type) {
		case map[string]interface{}:
			for key, value := range v {
				if key == "$ref" {
					ref, _ := value.(string)
					if !strings.HasPrefix(ref, "#/") {
						t.Errorf("%s: only local $refs are supported, got %q", where, ref)
						continue
					}
					cursor := interface{}(spec)
					for _, segment := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
						m, ok := cursor.(map[string]interface{})
						if !ok {
							cursor = nil
							break
						}
						cursor = m[segment]
					}
					if cursor == nil {
						t.Errorf("%s: unresolvable $ref %q", where, ref)
					}
					continue
				}
				checkRefs(value, where+"."+key)
			}
		case []interface{}:
			for _, item := range v {
				checkRefs(item, where)
			}
		}
	}
	checkRefs(spec, "spec")
}

// TestOpenAPISchemasMatchResponseModels keeps the published spec honest: if a
// field is added to or removed from a response struct, the spec must follow.
func TestOpenAPISchemasMatchResponseModels(t *testing.T) {
	spec := loadOpenAPISpec(t)
	schemas := spec["components"].(map[string]interface{})["schemas"].(map[string]interface{})

	cases := []struct {
		schemaName string
		model      interface{}
	}{
		{"GeocodeResponse", models.GeocodeAPIResponse{}},
		{"ReverseGeocodeResponse", models.ReverseGeocodeAPIResponse{}},
		{"GeoIPResponse", models.GeoIPAPIResponse{}},
		{"HealthStatus", models.HealthStatus{}},
	}

	for _, tc := range cases {
		schema, ok := schemas[tc.schemaName].(map[string]interface{})
		if !ok {
			t.Errorf("openapi.json is missing schema %s", tc.schemaName)
			continue
		}

		var modelFields []string
		typ := reflect.TypeOf(tc.model)
		for i := 0; i < typ.NumField(); i++ {
			tag := typ.Field(i).Tag.Get("json")
			name, _, _ := strings.Cut(tag, ",")
			if name == "" || name == "-" {
				continue
			}
			modelFields = append(modelFields, name)
		}

		properties, ok := schema["properties"].(map[string]interface{})
		if !ok {
			t.Errorf("%s: schema has no properties", tc.schemaName)
			continue
		}
		var documented []string
		for name := range properties {
			documented = append(documented, name)
		}

		var required []string
		for _, r := range schema["required"].([]interface{}) {
			required = append(required, r.(string))
		}

		sort.Strings(modelFields)
		sort.Strings(documented)
		sort.Strings(required)

		if !reflect.DeepEqual(modelFields, documented) {
			t.Errorf("%s: documented properties %v do not match %T's JSON fields %v",
				tc.schemaName, documented, tc.model, modelFields)
		}
		// These handlers always emit every field, so all of them are required.
		if !reflect.DeepEqual(modelFields, required) {
			t.Errorf("%s: required list %v does not match %T's JSON fields %v",
				tc.schemaName, required, tc.model, modelFields)
		}
	}
}

// TestOpenAPIErrorCodesAreReal guards against documenting error codes the
// service never actually returns.
func TestOpenAPIErrorCodesAreReal(t *testing.T) {
	spec := loadOpenAPISpec(t)

	schemas := spec["components"].(map[string]interface{})["schemas"].(map[string]interface{})
	errorSchema := schemas["ErrorResponse"].(map[string]interface{})
	errorObject := errorSchema["properties"].(map[string]interface{})["error"].(map[string]interface{})
	codeEnum := errorObject["properties"].(map[string]interface{})["code"].(map[string]interface{})["enum"].([]interface{})

	sources := []string{"handlers.go", "../middleware/auth.go", "../middleware/ratelimit.go"}
	var combined strings.Builder
	for _, src := range sources {
		data, err := os.ReadFile(src)
		if err != nil {
			t.Fatalf("Failed to read %s: %v", src, err)
		}
		combined.Write(data)
	}
	source := combined.String()

	if len(codeEnum) == 0 {
		t.Fatal("openapi.json documents no error codes")
	}
	for _, entry := range codeEnum {
		code := entry.(string)
		if !strings.Contains(source, `"`+code+`"`) {
			t.Errorf("openapi.json documents error code %q, but no handler emits it", code)
		}
	}
}

func contains(haystack []string, needle string) bool {
	for _, v := range haystack {
		if v == needle {
			return true
		}
	}
	return false
}
