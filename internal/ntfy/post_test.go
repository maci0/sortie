package ntfy

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPost(t *testing.T) {
	const topic = "sortie-00112233445566778899aabbccddeeff"
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = r.Method + " " + r.URL.Path + " " + string(b)
	}))
	c := &Client{Base: srv.URL + "/", HTTP: srv.Client()}
	if err := c.Post(t.Context(), topic, "hello"); err != nil || got != "POST /"+topic+" hello" {
		t.Errorf("Post = %v, server saw %q", err, got)
	}
	srv.Close()
	if err := c.Post(t.Context(), topic, "hello"); err == nil || strings.Contains(err.Error(), topic) {
		t.Errorf("error = %v; want one without the topic", err)
	}
}
