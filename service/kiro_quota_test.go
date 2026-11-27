package service

import "testing"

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
