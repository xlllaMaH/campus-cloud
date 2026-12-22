package main

import "testing"

func TestSlugFromHost(t *testing.T) {
	cases := map[string]string{
		"hello.localhost":      "hello",
		"hello.localhost:8080": "hello",
		"HeLLo.LocalHost:8080": "hello",
		"my-app2.localhost":    "my-app2",
		"localhost":            "",
		"localhost:8080":       "",
		"a.b.localhost":        "",
		"hello.example.com":    "",
		"hellolocalhost":       "",
		"1app.localhost":       "",
		"x.localhost":          "",
		".localhost":           "",
		"[::1]:8080":           "",
		"":                     "",
	}
	for host, want := range cases {
		got, ok := slugFromHost(host, "localhost")
		if got != want || ok != (want != "") {
			t.Errorf("slugFromHost(%q) = %q, %v; want %q", host, got, ok, want)
		}
	}
}
