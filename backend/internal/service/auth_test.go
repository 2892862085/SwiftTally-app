package service

import (
	"strings"
	"testing"
)

func TestNormalizeEmail(t *testing.T) {
	got, err := normalizeEmail("  Cat+1@Example.COM ")
	if err != nil || got != "cat+1@example.com" {
		t.Fatalf("unexpected normalized email %q, error %v", got, err)
	}
	for _, raw := range []string{"", "cat@", "@example.com", "a@b", "Name <cat@example.com>", "a@b.com\nother@c.com"} {
		if _, err := normalizeEmail(raw); err == nil {
			t.Errorf("accepted invalid email %q", raw)
		}
	}
}

func TestPasswordHash(t *testing.T) {
	for _, bad := range []string{"七个汉字的密码", "       \t", strings.Repeat("字", 129)} {
		if _, err := hashPassword(bad); err == nil {
			t.Error("accepted invalid password")
		}
	}
	const password = " 记录生活的点滴 "
	first, err := hashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	second, err := hashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	if first == second || strings.Contains(first, password) {
		t.Fatal("password hashes must be salted and must not contain the password")
	}
	if !checkPassword(password, first) || checkPassword(strings.TrimSpace(password), first) || checkPassword(password, "") {
		t.Fatal("password comparison must preserve all characters and reject an unset password")
	}
}
