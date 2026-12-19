package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// testServer has two tools: echo (a string and an integer, the string
// required) and big, whose result is larger than the cap, and boom, which
// panics.
func testServer() *Server {
	return &Server{Name: "tg", Version: "test", MaxMessage: 4096, MaxResult: 256, Tools: []ServerTool{
		{Name: "echo", Description: "Echoes.", Schema: Object(map[string]*Schema{
			"text": String("Some text.", 20), "n": Integer("A number.", 1, 50), "flag": {Type: "boolean"},
			"list": Array("Words.", &Schema{Type: "string", MaxLength: intp(5)}, 3), "kind": Enum("A kind.", "a", "b")}, "text"),
			Call: func(_ context.Context, args json.RawMessage) ToolResult {
				var v map[string]any
				_ = json.Unmarshal(args, &v)
				return ToolResult{Summary: "echoed", Data: v}
			}},
		{Name: "big", Description: "Too big.", Schema: Object(nil), Call: func(context.Context, json.RawMessage) ToolResult {
			return ToolResult{Summary: "big", Data: map[string]string{"x": strings.Repeat("x", 1000)}}
		}},
		{Name: "boom", Description: "Panics.", Schema: Object(nil), Call: func(context.Context, json.RawMessage) ToolResult {
			panic("the tool broke")
		}},
	}}
}

func intp(n int) *int { return &n }

const initLine = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"fake","version":"1"}}}`

// serve runs a server over the given input lines and returns its answers,
// one per line, and how Serve ended.
func serve(t *testing.T, s *Server, lines ...string) ([]map[string]json.RawMessage, error) {
	t.Helper()
	var out bytes.Buffer
	err := s.Serve(context.Background(), strings.NewReader(strings.Join(lines, "\n")+"\n"), &out)
	var answers []map[string]json.RawMessage
	for _, l := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if l == "" {
			continue
		}
		var m map[string]json.RawMessage
		if json.Unmarshal([]byte(l), &m) != nil {
			t.Fatalf("not JSON: %s", l)
		}
		answers = append(answers, m)
	}
	return answers, err
}

func errCode(t *testing.T, m map[string]json.RawMessage) int {
	t.Helper()
	var e RPCError
	if err := json.Unmarshal(m["error"], &e); err != nil {
		t.Fatalf("no error in %v", m)
	}
	return e.Code
}

// toolResult reads a tools/call answer.
func toolResult(t *testing.T, m map[string]json.RawMessage) (bool, map[string]json.RawMessage, string) {
	t.Helper()
	var r struct {
		Content []struct {
			Type, Text string
		} `json:"content"`
		StructuredContent map[string]json.RawMessage `json:"structuredContent"`
		IsError           bool                       `json:"isError"`
	}
	if err := json.Unmarshal(m["result"], &r); err != nil || len(r.Content) != 1 || r.Content[0].Type != "text" {
		t.Fatalf("not a tool result: %s", m["result"])
	}
	return r.IsError, r.StructuredContent, r.Content[0].Text
}

func TestServerInitialize(t *testing.T) {
	for asked, want := range map[string]string{"2025-06-18": "2025-06-18", "2024-11-05": "2024-11-05", "2099-01-01": Protocols[0]} {
		s := testServer()
		line := strings.Replace(initLine, "2025-06-18", asked, 1)
		got, err := serve(t, s, line, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
		if !errors.Is(err, ErrClosed) || len(got) != 1 {
			t.Fatalf("%s: %v %v", asked, err, got)
		}
		var res struct {
			ProtocolVersion string                     `json:"protocolVersion"`
			Capabilities    map[string]json.RawMessage `json:"capabilities"`
			ServerInfo      ServerInfo                 `json:"serverInfo"`
		}
		if err := json.Unmarshal(got[0]["result"], &res); err != nil || res.ProtocolVersion != want || res.Capabilities["tools"] == nil || res.ServerInfo.Name != "tg" {
			t.Errorf("%s: %s", asked, got[0]["result"])
		}
	}
	// Twice is refused; so is a version that is not a string.
	got, _ := serve(t, testServer(), initLine, strings.Replace(initLine, `"id":1`, `"id":2`, 1))
	if len(got) != 2 || errCode(t, got[1]) != codeInvalidRequest {
		t.Errorf("a second initialize: %v", got)
	}
	got, _ = serve(t, testServer(), `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":7}}`)
	if len(got) != 1 || errCode(t, got[0]) != codeInvalidParams {
		t.Errorf("a version that is a number: %v", got)
	}
}

// TestServerHostileClient: what the client side refuses from a server,
// the server refuses from a client.
func TestServerHostileClient(t *testing.T) {
	got, err := serve(t, testServer(),
		`{"jsonrpc":"2.0","id":5,"method":"tools/list"}`, // before initialize
		`{"jsonrpc":"2.0","id":6,"method":"ping"}`,       // ping is fine before it
		`not json`, // parse error
		`[{"jsonrpc":"2.0","id":7,"method":"ping"}]`,           // a batch
		`{"jsonrpc":"1.0","id":8,"method":"ping"}`,             // not 2.0
		`{"jsonrpc":"2.0","id":{"a":1},"method":"ping"}`,       // an id that is an object
		`{"jsonrpc":"2.0","id":1.5,"method":"ping"}`,           // an id that is not whole
		`{"jsonrpc":"2.0","id":99,"result":{}}`,                // a response to nothing: ignored
		`{"jsonrpc":"2.0","method":"notifications/cancelled"}`, // a notification: ignored
		initLine, //
		`{"jsonrpc":"2.0","id":"x","method":"resources/list"}`,                      // not offered
		`{"jsonrpc":"2.0","id":10,"method":"sampling/createMessage"}`,               // not offered
		`{"jsonrpc":"2.0","id":11,"method":"tools/list","params":{"cursor":"abc"}}`, // no pages
		`"x"`,  // valid JSON, not an object
		`1`,    // valid JSON, not an object
		`null`, // valid JSON, not an object
		`{"jsonrpc":"2.0","id":12,"method":"ping"`+",", // not valid JSON
	)
	if !errors.Is(err, ErrClosed) {
		t.Fatalf("Serve ended with %v", err)
	}
	wantCodes := []int{codeInvalidRequest, 0, codeParseError, codeInvalidRequest, codeInvalidRequest, codeInvalidRequest, codeInvalidRequest,
		0, codeMethodNotFound, codeMethodNotFound, codeInvalidParams,
		codeInvalidRequest, codeInvalidRequest, codeInvalidRequest, codeParseError}
	if len(got) != len(wantCodes) {
		t.Fatalf("%d answers, want %d: %v", len(got), len(wantCodes), got)
	}
	for i, want := range wantCodes {
		if want == 0 {
			if got[i]["error"] != nil {
				t.Errorf("answer %d: %v", i, got[i])
			}
			continue
		}
		if c := errCode(t, got[i]); c != want {
			t.Errorf("answer %d: code %d, want %d", i, c, want)
		}
	}
	// Answers to malformed messages carry a null id.
	if string(got[2]["id"]) != "null" || string(got[3]["id"]) != "null" {
		t.Errorf("ids %s %s", got[2]["id"], got[3]["id"])
	}

	// A line longer than the cap ends the session; nothing after it is read.
	s := testServer()
	got, err = serve(t, s, initLine, `{"jsonrpc":"2.0","id":2,"method":"ping","params":{"pad":"`+strings.Repeat("a", 5000)+`"}}`,
		`{"jsonrpc":"2.0","id":3,"method":"ping"}`)
	if !errors.Is(err, ErrTooLarge) || len(got) != 1 {
		t.Errorf("an oversized line: %v, %d answers", err, len(got))
	}
}

func TestServerToolsList(t *testing.T) {
	got, _ := serve(t, testServer(), initLine, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`, `{"jsonrpc":"2.0","id":3,"method":"tools/list","params":{}}`)
	if len(got) != 3 || string(got[1]["result"]) != string(got[2]["result"]) {
		t.Fatalf("tools/list is not stable: %v", got)
	}
	var res struct {
		Tools []struct {
			Name        string          `json:"name"`
			InputSchema json.RawMessage `json:"inputSchema"`
		} `json:"tools"`
		NextCursor *string `json:"nextCursor"`
	}
	if err := json.Unmarshal(got[1]["result"], &res); err != nil || len(res.Tools) != 3 || res.NextCursor != nil {
		t.Fatalf("%s", got[1]["result"])
	}
	if !strings.Contains(string(res.Tools[0].InputSchema), `"additionalProperties":false`) {
		t.Errorf("the schema is not closed: %s", res.Tools[0].InputSchema)
	}
}

func TestServerToolCall(t *testing.T) {
	call := func(id int, name, args string) string {
		return `{"jsonrpc":"2.0","id":` + string(rune('0'+id)) + `,"method":"tools/call","params":{"name":"` + name + `","arguments":` + args + `}}`
	}
	cases := []struct {
		name, args string
		ok         bool
		why        string
	}{
		{"echo", `{"text":"hello","n":3,"flag":true,"list":["a","b"],"kind":"a"}`, true, ""},
		{"echo", `{"text":"hello","extra":1}`, false, `unknown property "extra"`},
		{"echo", `{"text":"hello","text":"again"}`, false, "given twice"},
		{"echo", `{"n":3}`, false, `"text" is required`},
		{"echo", `{"text":5}`, false, "must be a string"},
		{"echo", `{"text":null}`, false, "null"},
		{"echo", `{"text":""}`, false, "must not be empty"},
		{"echo", `{"text":"` + strings.Repeat("x", 21) + `"}`, false, "at most 20 characters"},
		{"echo", `{"text":"a","n":2.5}`, false, "whole number"},
		{"echo", `{"text":"a","n":"3"}`, false, "whole number"},
		{"echo", `{"text":"a","n":1e1}`, false, "whole number"},
		{"echo", `{"text":"a","n":0}`, false, "at least 1"},
		{"echo", `{"text":"a","n":51}`, false, "at most 50"},
		{"echo", `{"text":"a","flag":"yes"}`, false, "true or false"},
		{"echo", `{"text":"a","list":[]}`, false, "at least 1 items"},
		{"echo", `{"text":"a","list":["a","b","c","d"]}`, false, "at most 3 items"},
		{"echo", `{"text":"a","list":["toolong"]}`, false, "at most 5 characters"},
		{"echo", `{"text":"a","list":"a"}`, false, "must be an array"},
		{"echo", `{"text":"a","kind":"c"}`, false, "must be one of"},
		{"echo", `["text"]`, false, "must be an object"},
		{"echo", `"text"`, false, "must be an object"},
		{"big", `{}`, false, "result_too_large"},
		{"boom", `{}`, false, "internal"},
	}
	for i, c := range cases {
		got, _ := serve(t, testServer(), initLine, call(2, c.name, c.args))
		if len(got) != 2 {
			t.Fatalf("case %d: %v", i, got)
		}
		isErr, data, text := toolResult(t, got[1])
		if isErr == c.ok {
			t.Errorf("case %d %s: isError %t: %s", i, c.args, isErr, text)
			continue
		}
		if c.ok {
			if string(data["text"]) != `"hello"` || !strings.HasPrefix(text, "echoed\n{") {
				t.Errorf("case %d: %v %q", i, data, text)
			}
			continue
		}
		var e struct{ Error ToolError }
		raw, _ := json.Marshal(data)
		_ = json.Unmarshal(raw, &e)
		if e.Error.Code == "" || !strings.Contains(e.Error.Code+" "+e.Error.Message, c.why) {
			t.Errorf("case %d %s: %+v, want %q", i, c.args, e.Error, c.why)
		}
	}
	// An unknown tool, a name that is not a string and arguments omitted.
	got, _ := serve(t, testServer(), initLine, call(2, "nosuch", `{}`),
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":5}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"big"}}`)
	if len(got) != 4 || errCode(t, got[1]) != codeInvalidParams || errCode(t, got[2]) != codeInvalidParams {
		t.Fatalf("%v", got)
	}
	if isErr, _, text := toolResult(t, got[3]); !isErr || !strings.Contains(text, "result_too_large") {
		t.Errorf("arguments left out: %s", text)
	}
}
