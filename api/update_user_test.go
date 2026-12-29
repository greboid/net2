package api

import (
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/greboid/net2/config"
	"github.com/greboid/net2/net2"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestActivateAndDeactivateAccessLevel(t *testing.T) {
	const cleared = `{"accessLevels":[0],"individualPermissions":[]}`
	tests := []struct {
		name       string
		action     string
		level      string
		wantStatus int
		wantPerms  string
	}{
		{"activate with level", "activateAndUpdate", `,"AccessLevel":5`, 200, `{"accessLevels":[5],"individualPermissions":[]}`},
		{"activate explicitly without access", "activateAndUpdate", `,"AccessLevel":0`, 200, cleared},
		{"activate without level", "activateAndUpdate", ``, 400, ""},
		{"activate with null level", "activateAndUpdate", `,"AccessLevel":null`, 400, ""},
		{"deactivate with level", "deactivateAndUpdate", `,"AccessLevel":5`, 200, `{"accessLevels":[5],"individualPermissions":[]}`},
		{"deactivate without level removes access", "deactivateAndUpdate", ``, 200, cleared},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var writes []string
			client := &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
				body := `[]`
				switch {
				case r.Method == http.MethodPut:
					data, _ := io.ReadAll(r.Body)
					writes = append(writes, r.URL.Path+" "+string(data))
				case strings.HasSuffix(r.URL.Path, "/customfieldnames"):
					body = `[{"id":1,"name":"StaffID"}]`
				case strings.Contains(r.URL.Query().Get("query"), "UsersEx"):
					body = `[{"userID":7}]`
				}
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
			})}
			site := net2.NewSite(&config.SiteConfig{ID: 1, LocalIDField: "StaffID"}, "client", "http://net2.invalid", client, slog.New(slog.DiscardHandler))
			manager := &net2.SiteManager{}
			if err := manager.Start([]*net2.Site{site}); err != nil {
				t.Fatalf("unable to start site: %v", err)
			}
			t.Cleanup(manager.Stop)
			server := &Server{Sites: manager}

			recorder := doRequest(t, server.GetRoutes(), http.MethodPost, "/api/v1/sites/1/users/7/"+tt.action,
				strings.NewReader(`{"FirstName":"Alice","LastName":"Smith"`+tt.level+`}`))
			if recorder.Code != tt.wantStatus {
				t.Fatalf("expected status %d, got %d: %s", tt.wantStatus, recorder.Code, recorder.Body.String())
			}
			if tt.wantPerms == "" {
				if len(writes) != 0 {
					t.Errorf("expected nothing to be written, got %q", writes)
				}
				return
			}
			if want := "/api/v1/users/7/doorpermissionset " + tt.wantPerms; !slices.Contains(writes, want) {
				t.Errorf("expected write %q, got %q", want, writes)
			}
		})
	}
}
