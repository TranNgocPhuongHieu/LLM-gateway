package service

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestCheckKiroQuotasChecksKeysConcurrentlyInOrder(t *testing.T) {
	var inFlight, peak atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		now := inFlight.Add(1)
		defer inFlight.Add(-1)
		for {
			old := peak.Load()
			if now <= old || peak.CompareAndSwap(old, now) {
				break
			}
		}
		time.Sleep(200 * time.Millisecond)
		key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if key == "bad" {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"error":"invalid key"}`)
			return
		}
		fmt.Fprintf(w, `{"data":{"name":%q,"credit_limit":100,"credit_used":25}}`, key)
	}))
	defer server.Close()
	oldURL := kiroQuotaURL
	kiroQuotaURL = server.URL
	t.Cleanup(func() { kiroQuotaURL = oldURL })

	credentials := []KiroQuotaCredential{
		{Label: "A", APIKey: "a"}, {Label: "B", APIKey: "bad"}, {Label: "C", APIKey: "c"}, {Label: "D", APIKey: " "},
	}
	started := time.Now()
	report := CheckKiroQuotas(context.Background(), credentials)
	elapsed := time.Since(started)

	// One by one this is 3 x 200 ms; in parallel it is about one call.
	if elapsed >= 500*time.Millisecond {
		t.Fatalf("CheckKiroQuotas took %v, keys were not checked concurrently", elapsed)
	}
	if peak.Load() < 2 {
		t.Fatalf("peak concurrent calls = %d, want at least 2", peak.Load())
	}
	if len(report.Keys) != len(credentials) {
		t.Fatalf("got %d rows, want %d", len(report.Keys), len(credentials))
	}
	for index, want := range []struct{ label, status, err string }{
		{"A", "ok", ""}, {"B", "error", "Kiro returned HTTP 401"}, {"C", "ok", ""}, {"D", "error", "Missing Kiro key"},
	} {
		row := report.Keys[index]
		if row.Label != want.label || row.Status != want.status || row.Error != want.err {
			t.Errorf("row %d = %+v, want label %s status %s error %q", index, row, want.label, want.status, want.err)
		}
	}
	if report.TotalLimit != 200 || report.TotalUsed != 50 || report.TotalRemaining != 150 {
		t.Errorf("totals = limit %v used %v remaining %v, want 200/50/150", report.TotalLimit, report.TotalUsed, report.TotalRemaining)
	}
}

func TestIsKiroBaseURLRecognizesRelayHosts(t *testing.T) {
	cases := map[string]bool{
		"https://kiro.pix4k.com":         true,
		"https://kiro.pix4k.com/":        true,
		"http://kiro.pix4k.com/v1":       true,
		" HTTPS://GATEWAY.PIX4K.COM/ ":   true,
		"https://gateway.pix4k.com/v1":   true,
		"https://gateway.pix4k.com.evil": false,
		"https://evilgateway.pix4k.com":  false,
		"https://pix4k.com":              false,
		"https://api.xpiki.com":          false,
		"":                               false,
	}
	for baseURL, want := range cases {
		if got := IsKiroBaseURL(baseURL); got != want {
			t.Errorf("IsKiroBaseURL(%q) = %v, want %v", baseURL, got, want)
		}
	}
}

func TestKiroQuotaURLStaysOnOriginalHost(t *testing.T) {
	if KiroQuotaURL != "https://kiro.pix4k.com/api/pub/quota" {
		t.Fatalf("KiroQuotaURL = %q, quota checks must keep the original Kiro host", KiroQuotaURL)
	}
}
