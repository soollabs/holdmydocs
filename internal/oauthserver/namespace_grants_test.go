package oauthserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"hmd/internal/auth"
)

func TestOAuthPerNamespaceRolesAndLiveRecheck(t *testing.T) {
	service, _, authn, _, clientID := newOAuthServiceFixture(t)
	if err := authn.SetUserPolicy("alice", []string{"read", "write"}, nil, map[string]auth.NamespaceRole{
		"notes": auth.NamespaceRoleWrite,
		"work":  auth.NamespaceRoleWrite,
	}); err != nil {
		t.Fatal(err)
	}
	session, ok := authn.Login("alice", "a-unique-long-test-password")
	if !ok {
		t.Fatal("Login after SetUserPolicy failed")
	}
	verifier := strings.Repeat("v", 43)
	challenge, err := s256Challenge(verifier)
	if err != nil {
		t.Fatal(err)
	}
	params := url.Values{
		"client_id":             {clientID},
		"redirect_uri":          {"https://client.example.test/callback"},
		"response_type":         {"code"},
		"state":                 {"opaque-state"},
		"scope":                 {"read write"},
		"resource":              {"https://wiki.example.test/_/mcp"},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
	}
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/_/oauth/authorize?"+params.Encode(), nil)
	started, err := service.StartAuthorization(req, session, []string{"notes", "work"})
	if err != nil || started.Prompt == nil {
		t.Fatalf("StartAuthorization: %+v, %v", started, err)
	}
	if len(started.Prompt.NamespaceOptions) != 2 || !started.Prompt.NamespaceOptions[0].CanWrite {
		t.Fatalf("NamespaceOptions = %+v, want 2 writable options", started.Prompt.NamespaceOptions)
	}
	// Approve read-only on notes and read/write on work.
	callback, err := service.CompleteAuthorizationWithGrants(
		started.Handle, started.FlowCookie, "alice", session, true, "read write", "selected",
		[]string{"notes", "work"},
		map[string]auth.NamespaceRole{"notes": auth.NamespaceRoleRead, "work": auth.NamespaceRoleWrite},
		[]string{"notes", "work"},
	)
	if err != nil {
		t.Fatalf("CompleteAuthorizationWithGrants: %v", err)
	}
	parsed, err := url.Parse(callback)
	if err != nil {
		t.Fatal(err)
	}
	resp := tokenPost(t, service.TokenHandler(), url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {parsed.Query().Get("code")},
		"redirect_uri":  {"https://client.example.test/callback"},
		"client_id":     {clientID},
		"code_verifier": {verifier},
		"resource":      {"https://wiki.example.test/_/mcp"},
	})
	if resp.Code != http.StatusOK {
		t.Fatalf("token exchange = %d: %s", resp.Code, resp.Body.String())
	}
	var payload struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	principal, ok := service.BearerVerifier().VerifyBearer(context.Background(), payload.AccessToken, mcpResourcePath)
	if !ok {
		t.Fatal("VerifyBearer failed")
	}
	if !principal.AllowsNamespaceFor("notes", auth.ScopeRead) || principal.AllowsNamespaceFor("notes", auth.ScopeWrite) {
		t.Errorf("notes grants = %+v, want read-only", principal.NamespaceGrants)
	}
	if !principal.AllowsNamespaceFor("work", auth.ScopeWrite) {
		t.Errorf("work grants = %+v, want write", principal.NamespaceGrants)
	}
	// AuthorizeUpload enforces per-namespace write role and live user namespace access.
	if service.AuthorizeUpload(context.Background(), principal.GrantID, principal.FamilyID, "alice", "notes/page", principal.Scopes) {
		t.Error("AuthorizeUpload allowed write on read-only OAuth namespace")
	}
	if !service.AuthorizeUpload(context.Background(), principal.GrantID, principal.FamilyID, "alice", "work/page", principal.Scopes) {
		t.Error("AuthorizeUpload denied write on writable OAuth namespace")
	}
	// Downgrade alice's user grant on work to read-only; live upload check must immediately deny.
	if err := authn.SetUserPolicy("alice", []string{"read", "write"}, nil, map[string]auth.NamespaceRole{
		"notes": auth.NamespaceRoleRead,
		"work":  auth.NamespaceRoleRead,
	}); err != nil {
		t.Fatal(err)
	}
	if service.AuthorizeUpload(context.Background(), principal.GrantID, principal.FamilyID, "alice", "work/page", principal.Scopes) {
		t.Error("AuthorizeUpload succeeded after user lost write permission on work")
	}
}
