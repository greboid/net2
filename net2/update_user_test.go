package net2

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/greboid/net2/config"
)

// newUserQuerySite returns a site with users 1-3 cached, whose user queries
// respond with the given body.
func newUserQuerySite(t *testing.T, response string) *Site {
	t.Helper()
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{},
			Body:       io.NopCloser(strings.NewReader(response)),
			Request:    req,
		}, nil
	})}
	site := NewSite(&config.SiteConfig{ID: 1, Name: "Test Site"}, "client", "http://net2.invalid", client, discardLogger())
	site.LocalIDField = "Field1_100"
	site.Users = map[int]*User{
		1: {ID: 1, FirstName: "Old"},
		2: {ID: 2, FirstName: "Bob"},
		3: {ID: 3, FirstName: "Carol"},
	}
	return site
}

func TestUpdateUserKeepsOtherUsers(t *testing.T) {
	site := newUserQuerySite(t, `[{"userID":1,"FirstName":"New"}]`)
	before := site.GetUsers()

	if err := site.UpdateUser(1); err != nil {
		t.Fatalf("UpdateUser failed: %v", err)
	}

	assertUserIDs(t, "after UpdateUser", site.GetUsers(), 1, 2, 3)
	if got := site.GetUser(1).FirstName; got != "New" {
		t.Errorf("expected user 1 to be refreshed, got first name %q", got)
	}
	// Readers may still be iterating the previously published map.
	if got := before[1].FirstName; got != "Old" {
		t.Errorf("previously published map was mutated, got first name %q", got)
	}
}

func TestUpdateUserRemovesOnlyInactiveUser(t *testing.T) {
	site := newUserQuerySite(t, `[]`)
	before := site.GetUsers()

	if err := site.UpdateUser(1); err != nil {
		t.Fatalf("UpdateUser failed: %v", err)
	}

	assertUserIDs(t, "after UpdateUser", site.GetUsers(), 2, 3)
	assertUserIDs(t, "previously published map", before, 1, 2, 3)
}

func TestUpdateUsersDropsMissingUsers(t *testing.T) {
	site := newUserQuerySite(t, `[{"userID":2,"FirstName":"Bob"}]`)

	if err := site.UpdateUsers(); err != nil {
		t.Fatalf("UpdateUsers failed: %v", err)
	}

	assertUserIDs(t, "after UpdateUsers", site.GetUsers(), 2)
}
