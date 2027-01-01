// Package sdkassets serves the browser widget from the gateway, the way
// Yidun serves load.min.js from its CDN: integrators can include
// <script src="https://gateway/sdk/v1/load.js"> without npm.
//
// The files are copies of packages/browser/src, refreshed with
// `make sync-sdk`; a test fails if they drift.
package sdkassets

import (
	"bytes"
	"embed"
	"encoding/json"
	"io/fs"
	"net/http"
	"path"
	"sync/atomic"
	"time"
)

//go:embed v1/*.js
var files embed.FS

var sealPlaceholder = []byte("const SEAL_CONFIG = null;")

// Files lists the published file names under /sdk/v1/.
func Files() []string {
	entries, _ := fs.ReadDir(files, "v1")
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

// Handler serves one file. Module scripts and module workers are fetched in
// CORS mode, so cross-origin pages need Access-Control-Allow-Origin; these
// are public files, so any origin may load them.
func Handler(name string) http.HandlerFunc {
	return HandlerWithSeal(name, nil)
}

type cachedSeal struct {
	bucket, key string
	ts          int64
	body        []byte
}

// HandlerWithSeal serves one file like Handler, and for signals.js injects the
// current rotating signal-sealing key returned by seal (stamped with current
// server Unix seconds) into SEAL_CONFIG in memory without altering disk files.
func HandlerWithSeal(name string, seal func() (bucket string, keyHex string)) http.HandlerFunc {
	var clockSeal func() (string, string, int64)
	if seal != nil {
		clockSeal = func() (string, string, int64) {
			b, k := seal()
			return b, k, time.Now().Unix()
		}
	}
	return HandlerWithSealClock(name, clockSeal)
}

// HandlerWithSealClock serves one file like HandlerWithSeal, injecting both the
// rotating hourly key and the server render timestamp ts so browsers with
// skewed local clocks compute accurate v2 seal timestamps.
func HandlerWithSealClock(name string, seal func() (bucket string, keyHex string, ts int64)) http.HandlerFunc {
	body, err := files.ReadFile(path.Join("v1", name))
	var cache atomic.Pointer[cachedSeal]
	return func(w http.ResponseWriter, r *http.Request) {
		if err != nil {
			http.NotFound(w, r)
			return
		}
		out := body
		if name == "signals.js" && seal != nil {
			if bucket, keyHex, ts := seal(); bucket != "" && keyHex != "" {
				if cur := cache.Load(); cur != nil && cur.bucket == bucket && cur.key == keyHex && cur.ts == ts {
					out = cur.body
				} else if cfg, merr := json.Marshal(struct {
					Bucket string `json:"bucket"`
					Key    string `json:"key"`
					TS     int64  `json:"ts"`
				}{Bucket: bucket, Key: keyHex, TS: ts}); merr == nil {
					repl := append([]byte("const SEAL_CONFIG = "), cfg...)
					repl = append(repl, ';')
					injected := bytes.Replace(body, sealPlaceholder, repl, 1)
					cache.Store(&cachedSeal{bucket: bucket, key: keyHex, ts: ts, body: injected})
					out = injected
				}
			}
		}
		h := w.Header()
		h.Set("Content-Type", "text/javascript; charset=utf-8")
		h.Set("Access-Control-Allow-Origin", "*")
		h.Set("Cross-Origin-Resource-Policy", "cross-origin")
		h.Set("X-Content-Type-Options", "nosniff")
		// Short cache: static SDK modules cache for 300 s; hosted signals.js
		// embeds server render timestamp ts for v2 60 s seal offset calibration,
		// so cap its HTTP cache lifetime at 30 s (well within 60 s + skew).
		if name == "signals.js" && seal != nil {
			h.Set("Cache-Control", "public, max-age=30")
		} else {
			h.Set("Cache-Control", "public, max-age=300")
		}
		_, _ = w.Write(out)
	}
}
