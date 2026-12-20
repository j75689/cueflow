package crew

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFetcherBlocksPrivateAddresses(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html><head><title>Local</title></head><body><p>secret admin page</p></body></html>"))
	}))
	defer srv.Close()

	_, err := NewFetcher(false).Fetch(context.Background(), srv.URL)
	if !errors.Is(err, ErrBlockedAddress) {
		t.Fatalf("loopback fetch must be blocked, got %v", err)
	}

	page, err := NewFetcher(true).Fetch(context.Background(), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if page.Title != "Local" || !strings.Contains(page.Text, "secret admin page") || strings.Contains(page.Text, "<p>") {
		t.Fatalf("page: %+v", page)
	}
}

// A page comes back whole however long its text (saving a long result is the caller's job); only one
// over the download limit is cut, and then the page says so.
func TestFetcherReturnsWholePageAndFlagsDownloadLimit(t *testing.T) {
	long := strings.Repeat("條文。", 12000) + "最後一條"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		switch r.URL.Path {
		case "/long":
			_, _ = w.Write([]byte("<html><body><p>" + long + "</p></body></html>"))
		case "/short":
			_, _ = w.Write([]byte("<html><body><p>short page</p></body></html>"))
		case "/huge":
			_, _ = w.Write([]byte("<html><body><p>" + strings.Repeat("a", 300) + "</p></body></html>"))
		}
	}))
	defer srv.Close()
	f := NewFetcher(true)

	page, err := f.Fetch(context.Background(), srv.URL+"/long")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(page.Text) != long || page.Truncated != "" {
		t.Fatalf("a long page should come back whole: %d characters, truncated %q", len([]rune(page.Text)), page.Truncated)
	}

	page, err = f.Fetch(context.Background(), srv.URL+"/short")
	if err != nil {
		t.Fatal(err)
	}
	res, _ := JSONResult(page)
	if want := `{"url":"` + srv.URL + `/short","title":"","text":"short page"}`; res != want {
		t.Fatalf("a short page: got %s want %s", res, want)
	}

	f.maxBytes = 100
	page, err = f.Fetch(context.Background(), srv.URL+"/huge")
	if err != nil {
		t.Fatal(err)
	}
	if page.Truncated != "the page is larger than 100 B; only its first 100 B were read" || len(page.Text) >= 100 {
		t.Fatalf("a page over the download limit: truncated %q, %d bytes of text", page.Truncated, len(page.Text))
	}
	// The note comes before the text, so a saved result's stub shows it.
	if res, _ := JSONResult(page); strings.Index(res, `"truncated"`) > strings.Index(res, `"text"`) {
		t.Fatalf("the note should come before the text: %s", res)
	}
}

func TestFetcherBlocksRedirectIntoPrivateNetwork(t *testing.T) {
	// A permitted-looking URL that redirects to loopback is still blocked at dial time.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://127.0.0.1:1/", http.StatusFound)
	}))
	defer srv.Close()
	f := NewFetcher(false)
	if _, err := f.Fetch(context.Background(), srv.URL); err == nil {
		t.Fatal("expected failure")
	}
}

func TestFetcherRejectsNonHTTP(t *testing.T) {
	for _, u := range []string{"file:///etc/passwd", "ftp://example.com", "/relative", "javascript:alert(1)"} {
		if _, err := NewFetcher(true).Fetch(context.Background(), u); err == nil {
			t.Errorf("%s should be rejected", u)
		}
	}
}

func TestBlockedIP(t *testing.T) {
	for ip, want := range map[string]bool{
		"127.0.0.1": true, "10.0.0.5": true, "192.168.1.1": true, "172.16.0.1": true, "169.254.169.254": true,
		"100.64.1.1": true, "::1": true, "fe80::1": true, "0.0.0.0": true,
		"1.1.1.1": false, "8.8.8.8": false, "2606:4700:4700::1111": false,
	} {
		if got := blockedIP(net.ParseIP(ip)); got != want {
			t.Errorf("%s: got %v want %v", ip, got, want)
		}
	}
}
