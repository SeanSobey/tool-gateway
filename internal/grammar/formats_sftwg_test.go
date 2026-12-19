package grammar

import (
	"strings"
	"testing"
)

// TestM4Formats checks the formats the sf and twg packs use, with values
// that could name another host or another org.
func TestM4Formats(t *testing.T) {
	cases := map[string]struct{ good, bad []string }{
		"sf-username": {
			good: []string{"dev.user@example.test", "a+b@example.test.uat", "x_y-z@sub.example.test"},
			bad: []string{"example-dev-org", "@example.test", ".dev@example.test", "-dev@example.test", "dev@example",
				"dev@-example.test", "dev@example.test/x", "dev@example.test:443", "https://dev@example.test", "dev user@example.test",
				"dev@@example.test", strings.Repeat("a", 70) + "@example.test"},
		},
		"sf-id":          {good: []string{"07L000000000001", "07L000000000001AAA"}, bad: []string{"07L00000000001", "07L000000000001AA", "../x", "07L00000000000-1"}},
		"sf-sobject":     {good: []string{"Account", "My_Object__c", "ns__Thing__mdt"}, bad: []string{"_Account", "Account.Name", "1Account", "Account Name"}},
		"sf-api-version": {good: []string{"62.0", "100.0"}, bad: []string{"62", "62.1", "latest", "6.0"}},
		"atlassian-site": {
			good: []string{"jira.example.test", "example", "a-b.example.test"},
			bad:  []string{"JIRA.example.test", "https://jira.example.test", "jira.example.test/wiki", "jira.example.test:443", "-jira.example.test", "jira..example.test", "jira.example.test."},
		},
		"jira-issue":       {good: []string{"PROJ-123", "AB_1-7", "10001"}, bad: []string{"proj-1", "PROJ-0", "PROJ-", "-1", "ari:cloud:jira::issue/1", "https://jira.example.test/browse/PROJ-1"}},
		"confluence-id":    {good: []string{"12345"}, bad: []string{"0", "12a", "https://x/1", "-1"}},
		"confluence-space": {good: []string{"ENG", "~557058:abc-def", "team_1"}, bad: []string{"ENG/x", "", "~", "ENG SPACE", "https://x"}},
	}
	for format, c := range cases {
		for _, v := range c.good {
			if !CheckFormat(format, v) {
				t.Errorf("%s refused %q", format, v)
			}
		}
		for _, v := range c.bad {
			if CheckFormat(format, v) {
				t.Errorf("%s accepted %q", format, v)
			}
		}
	}
}
