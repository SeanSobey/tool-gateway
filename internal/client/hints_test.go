package client

import "testing"

func TestReduceRemote(t *testing.T) {
	cases := map[string]string{
		"https://gitlab.example.test/group/project.git":        "group/project",
		"https://gitlab.example.test/group/sub/project":        "group/sub/project",
		"https://user@gitlab.example.test/group/project.git/":  "group/project",
		"ssh://git@gitlab.example.test:2222/group/project.git": "group/project",
		"git@gitlab.example.test:group/project.git":            "group/project",
		"gitlab.example.test:group/sub/project":                "group/sub/project",
		"":                                                     "",
		`C:\repos\project`:                                     "",
		"/srv/git/project.git":                                 "",
		"file:///srv/git/project.git":                          "",
		"https://gitlab.example.test/":                         "",
		"https://gitlab.example.test/a b.git":                  "",
	}
	for in, want := range cases {
		got, ok := ReduceRemote(in)
		if got != want || ok != (want != "") {
			t.Errorf("ReduceRemote(%q) = %q, %t; want %q", in, got, ok, want)
		}
	}
}
