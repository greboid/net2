package net2

import (
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/greboid/net2/config"
)

func TestAddRemoveAccessLevelPreservesPermissions(t *testing.T) {
	const individual = `{"accessLevels":[43,7],"individualPermissions":[{"id":501,"timezoneId":1},{"id":502,"timezoneId":2}],"other":true}`
	add := (*Site).AddUserAccessLevel
	remove := (*Site).RemoveUserAccessLevel
	tests := []struct {
		name    string
		status  int
		current string
		change  func(*Site, int, int) error
		level   int
		want    string // empty when nothing must be written
	}{
		{"add", 200, `{"accessLevels":[43,7],"individualPermissions":[]}`, add, 12, `{"accessLevels":[43,7,12],"individualPermissions":[]}`},
		{"add existing", 200, `{"accessLevels":[43,7],"individualPermissions":[]}`, add, 7, `{"accessLevels":[43,7],"individualPermissions":[]}`},
		{"remove", 200, `{"accessLevels":[43,7],"individualPermissions":[]}`, remove, 43, `{"accessLevels":[7],"individualPermissions":[]}`},
		{"remove last", 200, `{"accessLevels":[7],"individualPermissions":[]}`, remove, 7, `{"accessLevels":[],"individualPermissions":[]}`},
		{"add keeps everything else", 200, individual, add, 12, strings.Replace(individual, "[43,7]", "[43,7,12]", 1)},
		{"remove keeps everything else", 200, individual, remove, 7, strings.Replace(individual, "[43,7]", "[43]", 1)},
		{"remove individual", 200, individual, remove, 10502, strings.Replace(individual, `,{"id":502,"timezoneId":2}`, "", 1)},
		{"remove level sharing an area ID", 200, individual, remove, 502, individual},
		{"add to individual only", 200, `{"accessLevels":[],"individualPermissions":[{"id":501,"timezoneId":1}]}`, add, 12, `{"accessLevels":[12],"individualPermissions":[{"id":501,"timezoneId":1}]}`},
		{"fetch fails", 500, `{"accessLevels":[43,7]}`, add, 12, ""},
		{"invalid JSON", 200, `nope`, add, 12, ""},
		{"null response", 200, `null`, remove, 7, ""},
		{"no access levels", 200, `{}`, add, 12, ""},
		{"null access levels", 200, `{"accessLevels":null}`, add, 12, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var written string
			client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				status, body := http.StatusOK, `[{"userID":1}]`
				if strings.HasSuffix(req.URL.Path, "/users/1/doorpermissionset") {
					if req.Method == http.MethodPut {
						data, _ := io.ReadAll(req.Body)
						written = string(data)
					} else {
						status, body = tt.status, tt.current
					}
				}
				return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
			})}
			site := NewSite(&config.SiteConfig{ID: 1}, "client", "http://net2.invalid", client, discardLogger())
			site.LocalIDField = "Field1_100"
			// The cached name matches no known level: it must not be used.
			site.Users = map[int]*User{1: {ID: 1, AccessLevels: []string{"Renamed"}}}

			err := tt.change(site, 1, tt.level)
			if tt.want == "" {
				if err == nil {
					t.Error("expected an error")
				}
				if written != "" {
					t.Errorf("expected nothing to be written, got %s", written)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			var got, want any
			if err := json.Unmarshal([]byte(written), &got); err != nil {
				t.Fatalf("invalid JSON written %q: %v", written, err)
			}
			_ = json.Unmarshal([]byte(tt.want), &want)
			if !reflect.DeepEqual(got, want) {
				t.Errorf("wrote %s, want %s", written, tt.want)
			}
		})
	}
}

func TestIndividualPermissionsResolveToAreas(t *testing.T) {
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		body := `[{"userID":1,"AccessLevelName":"Individual: 00000001"}]`
		switch {
		case strings.HasSuffix(req.URL.Path, "/doorpermissionset"):
			body = `{"accessLevels":[7],"individualPermissions":[{"id":501,"timezoneId":1}]}`
		case strings.HasSuffix(req.URL.Path, "/accesslevels/areas"):
			body = `[{"areaId":501,"name":"Door A"}]`
		case strings.HasSuffix(req.URL.Path, "/accesslevels"):
			// Level 501 shares its ID with the area and must not be shown.
			body = `[{"id":7,"name":"Level 7"},{"id":501,"name":"Level 501"}]`
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
	})}
	site := NewSite(&config.SiteConfig{ID: 1}, "client", "http://net2.invalid", client, discardLogger())
	site.LocalIDField = "Field1_100"
	if err := site.UpdateAccessLevels(); err != nil {
		t.Fatalf("UpdateAccessLevels failed: %v", err)
	}
	if err := site.UpdateUsers(); err != nil {
		t.Fatalf("UpdateUsers failed: %v", err)
	}
	got := site.GetUser(1).AccessLevels
	if want := []string{"Level 7", "Idv: Door A"}; !reflect.DeepEqual(got, want) {
		t.Errorf("got access levels %q, want %q", got, want)
	}
}
