package viewer

import (
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// The address grammar and the identity reading are plain JavaScript (ui/lib.js, no DOM), checked
// under Node with a table that includes hostile hashes. Node is not part of the Go toolchain: a
// developer without it skips this test, CI sets AIVOICEBUS_REQUIRE_NODE so it cannot pass silently.
func TestLibJS(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		if os.Getenv("AIVOICEBUS_REQUIRE_NODE") != "" {
			t.Fatal("node is required (AIVOICEBUS_REQUIRE_NODE is set) but not installed")
		}
		t.Skip("no node: ui/lib.js not checked")
	}
	out, err := exec.Command(node, "testdata/lib_check.js").CombinedOutput()
	if err != nil {
		t.Fatalf("lib_check.js: %v\n%s", err, out)
	}
	if !strings.HasPrefix(string(out), "ok ") {
		t.Errorf("unexpected output: %s", out)
	}
}

// lib.js, traffic.js and needs.js are plain scripts the page loads before viewer.js: the page must name
// them in that order, the handler must serve them under the same CSP, and each script must read what
// the one before it publishes.
func TestPageLoadsLibTrafficAndNeedsBeforeViewer(t *testing.T) {
	html, err := os.ReadFile("ui/index.html")
	if err != nil {
		t.Fatal(err)
	}
	lib := strings.Index(string(html), `src="lib.js"`)
	traffic := strings.Index(string(html), `src="traffic.js"`)
	needs := strings.Index(string(html), `src="needs.js"`)
	view := strings.Index(string(html), `src="viewer.js"`)
	if lib < 0 || traffic < 0 || needs < 0 || view < 0 || lib > traffic || traffic > needs || needs > view {
		t.Errorf("index.html must load lib.js, traffic.js, needs.js, viewer.js in that order (%d, %d, %d, %d)", lib, traffic, needs, view)
	}
	js, _ := os.ReadFile("ui/viewer.js")
	if !regexp.MustCompile(`globalThis\)\.AVLib`).Match(js) || !strings.Contains(string(js), "AVTraffic") || !strings.Contains(string(js), "AVNeeds") {
		t.Error("viewer.js does not read AVLib, AVTraffic and AVNeeds")
	}
	njs, _ := os.ReadFile("ui/needs.js")
	if !strings.Contains(string(njs), "root.AVNeeds =") {
		t.Error("needs.js does not publish AVNeeds")
	}
	tjs, _ := os.ReadFile("ui/traffic.js")
	if !strings.Contains(string(tjs), "root.AVLib") || !strings.Contains(string(tjs), "root.AVTraffic =") {
		t.Error("traffic.js does not read AVLib and publish AVTraffic")
	}
}

// A script that asks for an element the page does not have throws on load and the page goes blank, and
// no Go test would see it. Every id the scripts look up, and every id an ARIA attribute points at, must
// be in index.html.
func TestEveryElementTheScriptsAskForIsInThePage(t *testing.T) {
	html, err := os.ReadFile("ui/index.html")
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, m := range regexp.MustCompile(`\sid="([^"]+)"`).FindAllStringSubmatch(string(html), -1) {
		ids[m[1]] = true
	}
	for _, f := range []string{"ui/viewer.js", "ui/traffic.js", "ui/needs.js"} {
		js, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		found := 0
		for _, m := range regexp.MustCompile(`(?:byId|\$)\("([a-z0-9-]+)"\)`).FindAllStringSubmatch(string(js), -1) {
			found++
			if !ids[m[1]] {
				t.Errorf("%s asks for #%s, which index.html does not have", f, m[1])
			}
		}
		if found == 0 {
			t.Errorf("%s: no element lookups found: has the helper been renamed?", f)
		}
	}
	for _, attr := range []string{"aria-controls", "aria-labelledby"} {
		for _, m := range regexp.MustCompile(attr+`="([^"]+)"`).FindAllStringSubmatch(string(html), -1) {
			for _, id := range strings.Fields(m[1]) {
				if !ids[id] {
					t.Errorf("%s points at #%s, which index.html does not have", attr, id)
				}
			}
		}
	}
}

// The three pages are tabs, so the markup must be a tab list a screen reader reads as one: a tablist
// holding tabs, each selected state spelled out, each tab controlling a tabpanel.
func TestThePagesAreAProperTabList(t *testing.T) {
	html, err := os.ReadFile("ui/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`role="tablist"`, `role="tab" id="tab-board"`, `role="tab" id="tab-traffic"`, `role="tab" id="tab-needs"`, `id="main-layout" role="tabpanel"`, `id="view-traffic" role="tabpanel"`, `id="view-needs" role="tabpanel"`,
		`aria-selected="true"`, `aria-selected="false"`} {
		if !strings.Contains(string(html), want) {
			t.Errorf("index.html lacks %s", want)
		}
	}
	// the timeline and the matrix scroll: a keyboard user must be able to reach them, and a screen reader must hear what they are
	for _, region := range []string{`id="matrix-wrap" tabindex="0" role="region" aria-label=`, `id="timeline-wrap" tabindex="0" role="region" aria-label=`} {
		if !strings.Contains(string(html), region) {
			t.Errorf("index.html lacks a labelled, focusable scroll region: %s", region)
		}
	}
	css, _ := os.ReadFile("ui/viewer.css")
	if !strings.Contains(string(css), "prefers-color-scheme: dark") {
		t.Error("viewer.css has no dark scheme")
	}
}
