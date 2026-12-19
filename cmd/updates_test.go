package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/knadh/listmonk/models"
)

type releaseTransport func(*http.Request) (*http.Response, error)

func (rt releaseTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return rt(req)
}

func TestLatestRelease(t *testing.T) {
	for _, tc := range []struct {
		name, payload string
		status        int
		want          string
		newer, fails  bool
	}{
		{"newer", `{"tag_name":"v7.10.0","published_at":"2026-12-19T08:00:00Z","html_url":"https://example.invalid"}`, 200, "v7.10.0", true, false},
		{"same", `{"tag_name":"v7.2.0"}`, 200, "v7.2.0", false, false},
		{"older", `{"tag_name":"v7.1.9"}`, 200, "v7.1.9", false, false},
		{"no releases", "{}", 404, "", false, false},
		{"draft", `{"tag_name":"v8.0.0","draft":true}`, 200, "", false, false},
		{"prerelease", `{"tag_name":"v8.0.0","prerelease":true}`, 200, "", false, false},
		{"beta tag", `{"tag_name":"v8.0.0-beta.2"}`, 200, "", false, false},
		{"nightly", `{"tag_name":"nightly"}`, 200, "", false, false},
		{"partial tag", `{"tag_name":"v8"}`, 200, "", false, false},
		{"invalid tag", `{"tag_name":"v8.0.0/other"}`, 200, "", false, false},
		{"rate limited", "{}", 403, "", false, true},
		{"invalid JSON", "{", 200, "", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &http.Client{Transport: releaseTransport(func(req *http.Request) (*http.Response, error) {
				if req.Method != http.MethodGet || req.URL.String() != "https://api.github.com/repos/afsecondcurve/listmonk_diy/releases/latest" ||
					req.Header.Get("Authorization") != "" || req.Body != nil {
					t.Fatal("unexpected update request")
				}
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.payload))}, nil
			})}
			got, err := latestRelease(t.Context(), client, "v7.2.0")
			if (err != nil) != tc.fails || (got == nil) != (tc.want == "") {
				t.Fatalf("release=%+v, err=%v", got, err)
			}
			if got == nil {
				return
			}
			u := got.Update
			if u.IsNew != tc.newer || u.ReleaseVersion != tc.want ||
				u.URL != "https://github.com/afsecondcurve/listmonk_diy/releases/tag/"+tc.want ||
				(tc.newer && u.ReleaseDate != "2026-12-19") {
				t.Fatalf("unexpected release %+v", u)
			}
		})
	}
}

func TestUpdateCheckCompatibility(t *testing.T) {
	for _, tc := range []struct {
		value       any
		field, want string
	}{
		{serverConfig{}, "update", "null"},
		{models.Settings{CheckUpdates: true}, "app.check_updates", "true"},
		{models.Settings{}, "app.check_updates", "false"},
	} {
		raw, err := json.Marshal(tc.value)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), fmt.Sprintf("%q:%s", tc.field, tc.want)) {
			t.Errorf("expected %s=%s", tc.field, tc.want)
		}
	}
}

func TestUpdateCheckStopsOnReload(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		(&App{}).checkUpdates(ctx, "v7.0.0", 24*time.Hour)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("update checker did not stop on cancellation")
	}
}
