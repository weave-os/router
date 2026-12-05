package main

import (
	"strings"
	"testing"
)

func TestParseDatabaseURLErrorOmitsConnectionString(t *testing.T) {
	cases := map[string]string{
		"unencoded slash in password": "postgres://router:pw-marker/xyz@postgres:5432/router?sslmode=disable",
		"stray percent in password":   "postgres://router:pw-marker%zz@postgres:5432/router",
		"control character":           "postgres://router:pw-marker@postgres:5432/router\x7f",
	}
	for name, dsn := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := parseDatabaseURL(dsn)
			if err == nil {
				t.Fatalf("parseDatabaseURL(%q) succeeded, want error", name)
			}
			msg := err.Error()
			for _, fragment := range []string{"pw-marker", "router:", "postgres:5432", "xyz"} {
				if strings.Contains(msg, fragment) {
					t.Fatalf("parse error %q echoes DSN fragment %q", msg, fragment)
				}
			}
		})
	}
}

func TestParseDatabaseURLAcceptsEncodedPassword(t *testing.T) {
	u, err := parseDatabaseURL("postgres://router:pw%2Fxyz@postgres:5432/router?sslmode=disable")
	if err != nil {
		t.Fatalf("parseDatabaseURL: %v", err)
	}
	if got, _ := u.User.Password(); got != "pw/xyz" {
		t.Fatalf("password = %q, want decoded value", got)
	}
	if u.Path != "/router" {
		t.Fatalf("path = %q, want /router", u.Path)
	}
}
