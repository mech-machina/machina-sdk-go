package voiced_test

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mech-machina/machina-sdk-go/voiced"
)

// TestClient_Speech pins the request voiced receives, the audio returned and a refusal.
func TestClient_Speech(t *testing.T) {
	var method, path, body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-Key") != "good" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		b, _ := io.ReadAll(r.Body)
		method, path, body = r.Method, r.URL.Path, string(b)
		_, _ = io.WriteString(w, "RIFF")
	}))
	defer srv.Close()

	c, err := voiced.New(voiced.Config{BaseURL: srv.URL + "/", APIKey: "good"})
	if err != nil {
		t.Fatal(err)
	}
	audio, err := c.Speech(t.Context(), voiced.Request{Text: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = audio.Close() }()
	got, err := io.ReadAll(audio)
	if err != nil || string(got) != "RIFF" {
		t.Errorf("audio = %q, %v", got, err)
	}
	if method != http.MethodPost || path != "/v1/voice" || body != `{"text":"hi"}` {
		t.Errorf("request = %s %s %s", method, path, body)
	}

	bad, err := voiced.New(voiced.Config{BaseURL: srv.URL, APIKey: "bad"})
	if err != nil {
		t.Fatal(err)
	}
	var status *voiced.StatusError
	if _, err := bad.Speech(t.Context(), voiced.Request{Text: "hi"}); !errors.As(err, &status) || status.Code != 401 || status.Message != "unauthorized" {
		t.Errorf("refusal = %v", err)
	}
}

// TestClient_Transcribe pins the upload and the text returned.
func TestClient_Transcribe(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = r.URL.Path + " " + r.Header.Get("Content-Type") + " " + string(b)
		_, _ = io.WriteString(w, `{"text":"hello"}`)
	}))
	defer srv.Close()
	c, err := voiced.New(voiced.Config{BaseURL: srv.URL, APIKey: "k"})
	if err != nil {
		t.Fatal(err)
	}
	text, err := c.Transcribe(t.Context(), strings.NewReader("RIFF"))
	if err != nil || text != "hello" || got != "/v1/transcribe audio/wav RIFF" {
		t.Errorf("text %q, %v; request %q", text, err, got)
	}
}

func TestNew_RefusesBadConfig(t *testing.T) {
	for name, cfg := range map[string]voiced.Config{
		"no url":     {APIKey: "k"},
		"no scheme":  {BaseURL: "localhost:8080", APIKey: "k"},
		"no api key": {BaseURL: "http://localhost:8080"},
	} {
		if _, err := voiced.New(cfg); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
