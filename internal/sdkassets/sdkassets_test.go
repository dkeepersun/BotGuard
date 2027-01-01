package sdkassets

import (
	"bytes"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The embedded copies must match the browser package byte for byte.
func TestInSyncWithBrowserPackage(t *testing.T) {
	src, err := filepath.Glob("../../packages/browser/src/*.js")
	if err != nil || len(src) == 0 {
		t.Fatalf("browser sources: %v", err)
	}
	var names []string
	for _, p := range src {
		name := filepath.Base(p)
		names = append(names, name)
		want, _ := os.ReadFile(p)
		got, err := files.ReadFile("v1/" + name)
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s differs from packages/browser/src: run `make sync-sdk`", name)
		}
	}
	if !slices.Equal(names, Files()) {
		t.Errorf("file sets differ: %v vs %v", names, Files())
	}
}

func TestHandlerHeaders(t *testing.T) {
	for _, name := range []string{"load.js", "argon2id.js", "solver.js", "worker.js", "botguard.js"} {
		w := httptest.NewRecorder()
		Handler(name)(w, httptest.NewRequest("GET", "/sdk/v1/"+name, nil))
		if w.Code != 200 || w.Header().Get("Access-Control-Allow-Origin") != "*" || w.Header().Get("Content-Type") != "text/javascript; charset=utf-8" {
			t.Fatalf("%s: %d %v", name, w.Code, w.Header())
		}
	}
	w := httptest.NewRecorder()
	Handler("nope.js")(w, httptest.NewRequest("GET", "/sdk/v1/nope.js", nil))
	if w.Code != 404 {
		t.Fatalf("missing file: %d", w.Code)
	}
}

func TestHandlerWithSealInjectsSignalsConfigOnly(t *testing.T) {
	plainW := httptest.NewRecorder()
	Handler("signals.js")(plainW, httptest.NewRequest("GET", "/sdk/v1/signals.js", nil))
	if !strings.Contains(plainW.Body.String(), "const SEAL_CONFIG = null;") || plainW.Header().Get("Cache-Control") != "public, max-age=300" {
		t.Fatalf("plain Handler must serve SEAL_CONFIG = null with max-age=300: %v", plainW.Header())
	}

	bucket, key := "497222", strings.Repeat("ab", 32)
	ts := int64(1790000123)
	h := HandlerWithSealClock("signals.js", func() (string, string, int64) { return bucket, key, ts })

	w := httptest.NewRecorder()
	h(w, httptest.NewRequest("GET", "/sdk/v1/signals.js", nil))
	if w.Code != 200 || w.Header().Get("Cache-Control") != "public, max-age=30" {
		t.Fatalf("%d %v", w.Code, w.Header())
	}
	want := `const SEAL_CONFIG = {"bucket":"497222","key":"` + key + `","ts":1790000123};`
	if strings.Contains(w.Body.String(), "const SEAL_CONFIG = null;") || !strings.Contains(w.Body.String(), want) {
		t.Fatalf("seal config not injected: %s", w.Body.String())
	}

	// Subsequent second within the same hour updates ts (not stale from hour start),
	// and next hour bucket rotates dynamically without restarting the handler.
	ts = 1790000999
	wSameHour := httptest.NewRecorder()
	h(wSameHour, httptest.NewRequest("GET", "/sdk/v1/signals.js", nil))
	wantSameHour := `const SEAL_CONFIG = {"bucket":"497222","key":"` + key + `","ts":1790000999};`
	if !strings.Contains(wSameHour.Body.String(), wantSameHour) {
		t.Fatalf("intra-hour ts did not refresh: %s", wSameHour.Body.String())
	}

	bucket, key, ts = "497223", strings.Repeat("cd", 32), 1790003605
	w2 := httptest.NewRecorder()
	h(w2, httptest.NewRequest("GET", "/sdk/v1/signals.js", nil))
	want2 := `const SEAL_CONFIG = {"bucket":"497223","key":"` + key + `","ts":1790003605};`
	if !strings.Contains(w2.Body.String(), want2) {
		t.Fatalf("rotated seal config missing: %s", w2.Body.String())
	}

	// Other files are untouched by HandlerWithSeal and keep 300 s public caching.
	rawBot, _ := files.ReadFile("v1/botguard.js")
	wb := httptest.NewRecorder()
	HandlerWithSeal("botguard.js", func() (string, string) { return bucket, key })(wb, httptest.NewRequest("GET", "/sdk/v1/botguard.js", nil))
	if !bytes.Equal(wb.Body.Bytes(), rawBot) || wb.Header().Get("Cache-Control") != "public, max-age=300" {
		t.Fatalf("botguard.js modified or wrong cache header: %v", wb.Header())
	}
}
