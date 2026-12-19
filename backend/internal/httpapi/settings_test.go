package httpapi

import (
	"encoding/json"
	"net"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/2892862085/SwiftTally-app/backend/internal/mcp"
)

func TestCategoryIconFormats(t *testing.T) {
	svg := `svg:<svg t="1797594460541" class="icon" viewBox="0 0 1024 1024" version="1.1" xmlns="http://www.w3.org/2000/svg" p-id="1259" width="200" height="200"><path d="M711.25 348.5c-28.54 0-51.75-23.21-51.75-51.75S682.71 245 711.25 245Z" fill="#333333" p-id="1260"></path><path d="M82.69 866.5a426 65.5 0 1 0 852 0 426 65.5 0 1 0-852 0Z" fill="#2B83ED"/></svg>`
	for _, v := range []string{"", "builtin:paw", svg, "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="} {
		if e := validateIcon(v); e != nil {
			t.Fatal(e)
		}
	}
	for _, bad := range []string{
		"builtin:missing", "data:image/png;base64,Zm9v", "svg:<svg></svg>",
		`svg:<svg onload="alert(1)"><path d="M1 1Z"/></svg>`,
		`svg:<svg><script/><path d="M0 0Z"/></svg>`,
		`svg:<svg><path fill="url(https://example.com)" d="M0 0Z"/></svg>`,
		`svg:<svg><foreignObject/></svg>`,
		`svg:<!DOCTYPE svg><svg><path d="M0 0Z"/></svg>`,
	} {
		if validateIcon(bad) == nil {
			t.Fatalf("accepted invalid icon %q", bad)
		}
	}
}
func TestAgentPermissions(t *testing.T) {
	scopes := map[string]bool{}
	c := &mcpConnection{Allowed: []string{"entry_options", "draft_status", "entry_record", "entry_prepare"}}
	for _, tool := range mcp.Tools() {
		if scopes[tool.Name] || mcp.ToolScope[tool.Name] == "" || tool.InputSchema == nil || tool.OutputSchema == nil {
			t.Fatal(tool.Name)
		}
		scopes[tool.Name] = true
		c.Scopes = append(c.Scopes, mcp.ToolScope[tool.Name])
	}
	if len(scopes) != len(mcp.ToolScope) {
		t.Fatal("scope list differs from tools/list")
	}
	for _, n := range []string{"entry_record", "entry_prepare", "entries_search", "unknown"} {
		if requireScope(c, n) == nil {
			t.Fatal(n)
		}
	}
	if requireScope(c, "entry_options") != nil || requireScope(c, "draft_status") != nil {
		t.Fatal("read tools blocked")
	}
	c.Write = true
	if requireScope(c, "entry_record") != nil || requireScope(c, "entries_search") == nil {
		t.Fatal("write mode bypassed tool selection")
	}
	c.Allowed = nil
	if requireScope(c, "entry_record") == nil {
		t.Fatal("legacy grants cannot authorize direct posting")
	}
}
func TestCredentialIsolation(t *testing.T) {
	t.Setenv("ST_SETTINGS_KEY", strings.Repeat("x", 48))
	secret := "test-only-value"
	encrypted, err := cryptValue("ai:first", secret, false)
	if err != nil || strings.Contains(encrypted, secret) {
		t.Fatal("encryption failed")
	}
	if _, e := cryptValue("ai:second", encrypted, true); e == nil {
		t.Fatal("decryption was not scoped to the user")
	}
	if v, e := cryptValue("ai:first", encrypted, true); e != nil || v != secret {
		t.Fatal("decryption failed")
	}
	profile, _ := json.Marshal(aiProfile{secret: encrypted, HasKey: true})
	if strings.Contains(string(profile), encrypted) {
		t.Fatal("credential returned to browser")
	}
}
func TestServiceNetworkAndProxy(t *testing.T) {
	for _, address := range []string{"127.0.0.1", "::1", "0.0.0.0", "::ffff:10.0.0.1", "169.254.169.254", "fd00::1", "100.80.0.2"} {
		if publicServiceIP(net.ParseIP(address)) {
			t.Fatal(address)
		}
	}
	r := httptest.NewRequest("GET", "https://example.com/", nil)
	r.Header.Set("X-Forwarded-For", "203.0.113.1, 203.0.113.2")
	r.RemoteAddr = "198.51.100.8:8080"
	if clientIP(r) != "198.51.100.8" {
		t.Fatal("untrusted X-Forwarded-For")
	}
	r.RemoteAddr = "127.0.0.1:3000"
	if clientIP(r) != "203.0.113.2" {
		t.Fatal("expected last forwarded address")
	}
	if browserName("Chrome/1 Safari/1 Edg/1") != "Edge" {
		t.Fatal("unexpected browser")
	}
}

func TestPuzzleBoundToPolicyAndID(t *testing.T) {
	key := []byte("only-for-test")
	c := signup{Version: 1, PictureType: "normal"}
	signed := puzzleDigest(key, c, "first", "AbC4")
	if signed != puzzleDigest(key, c, "first", " abc4 ") {
		t.Fatal("ordinary CAPTCHA should ignore case")
	}
	if signed == puzzleDigest(key, c, "first", "abc5") || signed == puzzleDigest(key, c, "second", "AbC4") {
		t.Fatal("answer or challenge mismatch accepted")
	}
	c.PictureType = "chinese"
	if signed == puzzleDigest(key, c, "first", "AbC4") {
		t.Fatal("accepted old type")
	}
	current := puzzleDigest(key, c, "first", "小花猫")
	if current == puzzleDigest(key, c, "first", "小猫花") {
		t.Fatal("Chinese order ignored")
	}
	c.Version++
	if current == puzzleDigest(key, c, "first", "小花猫") {
		t.Fatal("old policy accepted")
	}
}
