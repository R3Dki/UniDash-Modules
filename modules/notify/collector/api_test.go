package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// TestFollow: the channels are read again when the stream connects and whenever they change, not for other tables
// or the feed's own messages.
func TestFollow(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("feeds") != "self/notify" || r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "no", 403)
			return
		}
		io.WriteString(w, `{"f":"server/notify","m":"notify","d":{"channels":[]}}`+"\n"+`{"f":"server/notify","records":"other"}`+"\n"+
			`{"f":"server/notify","m":"notify","records":"channels"}`+"\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()
	var n atomic.Int32
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { (&api{base: srv.URL, token: "tok"}).follow(ctx, func() { n.Add(1) }); close(done) }()
	for deadline := time.Now().Add(5 * time.Second); n.Load() < 2 && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	cancel()
	<-done
	if n.Load() != 2 {
		t.Errorf("read the channels %d times, not 2", n.Load())
	}
}
