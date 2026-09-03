package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/hackclub/geocoder/internal/cache"
	"github.com/hackclub/geocoder/internal/geocoding"
	"github.com/hackclub/geocoder/internal/geoip"
)

const hackClubOrgID = "https://hackclub.com/#organization"

var jsonLDBlockRE = regexp.MustCompile(`(?s)<script[^>]+type="application/ld\+json"[^>]*>(.*?)</script>`)

// renderDocsHomepage renders the homepage the same way the running server does,
// by executing HandleDocs from the repository root so the template resolves.
func renderDocsHomepage(t *testing.T) string {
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

	req := httptest.NewRequest("GET", "/", nil)
	w := httptest.NewRecorder()
	handlers.HandleDocs(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("Expected status 200 rendering homepage, got %d", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); ct != "text/html" {
		t.Errorf("Expected Content-Type text/html, got %q", ct)
	}

	return w.Body.String()
}

// homepageJSONLD returns the parsed JSON-LD graph nodes keyed by @type.
func homepageJSONLD(t *testing.T) map[string]map[string]interface{} {
	t.Helper()

	body := renderDocsHomepage(t)

	matches := jsonLDBlockRE.FindAllStringSubmatch(body, -1)
	if len(matches) == 0 {
		t.Fatal("No application/ld+json block found on the homepage")
	}

	nodes := make(map[string]map[string]interface{})
	for _, match := range matches {
		raw := strings.TrimSpace(match[1])

		// The template engine must emit the JSON-LD verbatim; any HTML/JS
		// escaping of the payload would make it unparseable for agents.
		if strings.Contains(raw, `<`) || strings.Contains(raw, `&`) {
			t.Fatalf("JSON-LD payload was escaped by the template engine: %s", raw)
		}

		var doc map[string]interface{}
		if err := json.Unmarshal([]byte(raw), &doc); err != nil {
			t.Fatalf("JSON-LD block is not valid JSON: %v\n%s", err, raw)
		}

		if ctx, _ := doc["@context"].(string); ctx != "https://schema.org" {
			t.Errorf("Expected @context https://schema.org, got %v", doc["@context"])
		}

		graph, ok := doc["@graph"].([]interface{})
		if !ok {
			t.Fatalf("Expected JSON-LD @graph array, got %T", doc["@graph"])
		}

		for _, entry := range graph {
			node, ok := entry.(map[string]interface{})
			if !ok {
				t.Fatalf("Expected @graph entries to be objects, got %T", entry)
			}
			nodeType, ok := node["@type"].(string)
			if !ok {
				t.Fatalf("Expected @graph entry to have a string @type, got %v", node["@type"])
			}
			nodes[nodeType] = node
		}
	}

	return nodes
}

func requireString(t *testing.T, node map[string]interface{}, nodeType, field string) string {
	t.Helper()
	value, ok := node[field].(string)
	if !ok || strings.TrimSpace(value) == "" {
		t.Errorf("%s JSON-LD is missing a non-empty %q", nodeType, field)
		return ""
	}
	return value
}

func TestHomepageHasJSONLDIdentity(t *testing.T) {
	nodes := homepageJSONLD(t)

	app, ok := nodes["SoftwareApplication"]
	if !ok {
		t.Fatal("Homepage JSON-LD is missing a SoftwareApplication node")
	}

	requireString(t, app, "SoftwareApplication", "name")
	requireString(t, app, "SoftwareApplication", "description")
	requireString(t, app, "SoftwareApplication", "applicationCategory")

	if url := requireString(t, app, "SoftwareApplication", "url"); url != "" && !strings.HasPrefix(url, "https://geocoder.hackclub.com") {
		t.Errorf("Expected SoftwareApplication url to point at geocoder.hackclub.com, got %q", url)
	}

	offers, ok := app["offers"].(map[string]interface{})
	if !ok {
		t.Fatal("SoftwareApplication JSON-LD is missing an offers object")
	}
	if offerType, _ := offers["@type"].(string); offerType != "Offer" {
		t.Errorf("Expected offers @type Offer, got %v", offers["@type"])
	}
	requireString(t, offers, "Offer", "price")
	requireString(t, offers, "Offer", "priceCurrency")

	features, ok := app["featureList"].([]interface{})
	if !ok || len(features) == 0 {
		t.Error("SoftwareApplication JSON-LD is missing a non-empty featureList")
	}

	// The application must be attributable to a publisher agents can resolve.
	provider, ok := app["provider"].(map[string]interface{})
	if !ok {
		t.Fatal("SoftwareApplication JSON-LD is missing a provider reference")
	}
	if id, _ := provider["@id"].(string); id != hackClubOrgID {
		t.Errorf("Expected provider @id %q, got %v", hackClubOrgID, provider["@id"])
	}

	website, ok := nodes["WebSite"]
	if !ok {
		t.Fatal("Homepage JSON-LD is missing a WebSite node")
	}
	requireString(t, website, "WebSite", "name")
	requireString(t, website, "WebSite", "url")
}

func TestHomepageOrganizationSchemaCompleteness(t *testing.T) {
	nodes := homepageJSONLD(t)

	org, ok := nodes["Organization"]
	if !ok {
		t.Fatal("Homepage JSON-LD is missing an Organization node")
	}

	if id, _ := org["@id"].(string); id != hackClubOrgID {
		t.Errorf("Expected Organization @id %q, got %v", hackClubOrgID, org["@id"])
	}
	if name := requireString(t, org, "Organization", "name"); name != "Hack Club" {
		t.Errorf("Expected Organization name %q, got %q", "Hack Club", name)
	}
	requireString(t, org, "Organization", "description")
	requireString(t, org, "Organization", "url")
	requireString(t, org, "Organization", "logo")

	address, ok := org["address"].(map[string]interface{})
	if !ok {
		t.Fatal("Organization JSON-LD is missing a PostalAddress")
	}
	if addrType, _ := address["@type"].(string); addrType != "PostalAddress" {
		t.Errorf("Expected address @type PostalAddress, got %v", address["@type"])
	}
	for _, field := range []string{"streetAddress", "addressLocality", "addressRegion", "postalCode", "addressCountry"} {
		requireString(t, address, "PostalAddress", field)
	}

	contactPoints, ok := org["contactPoint"].([]interface{})
	if !ok || len(contactPoints) == 0 {
		t.Fatal("Organization JSON-LD is missing a non-empty contactPoint array")
	}

	hasEmail := false
	hasTelephone := false
	for i, entry := range contactPoints {
		contact, ok := entry.(map[string]interface{})
		if !ok {
			t.Fatalf("Expected contactPoint[%d] to be an object, got %T", i, entry)
		}
		if contactType, _ := contact["@type"].(string); contactType != "ContactPoint" {
			t.Errorf("Expected contactPoint[%d] @type ContactPoint, got %v", i, contact["@type"])
		}
		requireString(t, contact, "ContactPoint", "contactType")
		if email, _ := contact["email"].(string); strings.Contains(email, "@") {
			hasEmail = true
		}
		if phone, _ := contact["telephone"].(string); strings.TrimSpace(phone) != "" {
			hasTelephone = true
		}
	}
	if !hasEmail {
		t.Error("Organization contactPoint is missing an email address")
	}
	if !hasTelephone {
		t.Error("Organization contactPoint is missing a telephone number")
	}

	sameAs, ok := org["sameAs"].([]interface{})
	if !ok || len(sameAs) == 0 {
		t.Error("Organization JSON-LD is missing a non-empty sameAs array")
	}
}
