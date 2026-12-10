package importhttp

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestClientHonorsRetryAfter(t *testing.T) {
	requests := make(chan time.Time, 2)
	server := httptest.NewServer(http.HandlerFunc(func(reply http.ResponseWriter, request *http.Request) {
		requests <- time.Now()
		if request.URL.Path == "/busy" {
			reply.Header().Set("Retry-After", "1")
			reply.WriteHeader(http.StatusTooManyRequests)
		}
		fmt.Fprintln(reply, "test")
	}))
	defer server.Close()
	stop := make(chan struct{})
	client, done := NewClient(stop, time.Millisecond)
	defer func() {
		close(stop)
		<-done
	}()
	for _, path := range []string{"/busy", "/ready"} {
		request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		if err := response.Body.Close(); err != nil {
			t.Fatal(err)
		}
	}
	first, second := <-requests, <-requests
	if second.Sub(first) < time.Second {
		t.Fatalf("second request sent after %v, want at least 1s", second.Sub(first))
	}
}
