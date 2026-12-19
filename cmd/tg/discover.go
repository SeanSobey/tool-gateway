package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/SeanSobey/tool-gateway/internal/discover"
)

// listFlag collects a flag given more than once.
type listFlag []string

func (l *listFlag) String() string     { return strings.Join(*l, ", ") }
func (l *listFlag) Set(v string) error { *l = append(*l, v); return nil }

// pairs reads NAME=VALUE entries into a map; a name given twice is an error.
func pairs(what string, l listFlag) (map[string]string, error) {
	out := map[string]string{}
	for _, e := range l {
		k, v, ok := strings.Cut(e, "=")
		if !ok || k == "" || v == "" {
			return nil, fmt.Errorf("--%s takes <--flag>=<value>, got %q", what, e)
		}
		if _, dup := out[k]; dup {
			return nil, fmt.Errorf("--%s names %s twice", what, k)
		}
		out[k] = v
	}
	return out, nil
}

// readListing reads a captured listing of the given format. It reads files
// only; no CLI is run.
func readListing(from, file, describe string, mo discover.MCPOptions) (*discover.Listing, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	switch from {
	case discover.FormatSF:
		if describe != "" {
			return nil, fmt.Errorf("an sf listing has no describe folder")
		}
		return discover.ReadSF(data)
	case discover.FormatTwg:
		return discover.ReadTwg(data, describe)
	case discover.FormatMCP, discover.FormatGcx, discover.FormatRd, discover.FormatM365:
		if describe != "" {
			return nil, fmt.Errorf("a %s listing has no describe folder", from)
		}
		switch from {
		case discover.FormatGcx:
			return discover.ReadGcx(data)
		case discover.FormatRd:
			return discover.ReadRd(data)
		case discover.FormatM365:
			return discover.ReadM365(data)
		}
		return discover.ReadMCP(data, mo)
	}
	return nil, fmt.Errorf("--from must be sf, twg, mcp, gcx, rd or m365, got %q", from)
}

// runPacksGenerate writes a draft grammar from a captured listing.
func runPacksGenerate(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("tg packs generate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	from := fs.String("from", "", "listing format: sf (sf commands --json), twg (twg help-map --all -o json), mcp (an MCP server's tools/list result), gcx (gcx commands -o json --flat with help), rd or m365 (a parsed help capture)")
	prefix := fs.String("prefix", "", "mcp only: cut this from the start of tool names (demo_)")
	listing := fs.String("listing", "", "the captured listing")
	describe := fs.String("describe", "", "twg only: folder of twg help describe outputs")
	packID := fs.String("pack", "", "the pack id the grammar is for")
	versions := fs.String("versions", "", `the backend version range, such as ">=2.126.4 <3.0.0"`)
	out := fs.String("out", "", "file to write; standard output when not given")
	var commands, reads, forbid, targets, maps listFlag
	fs.Var(&maps, "map", "mcp only: <tool>=<command words>, where the rule gives none or the wrong ones (repeat)")
	fs.Var(&commands, "command", "a command path to include (repeat)")
	fs.Var(&reads, "read", "a command a person states is a read, for a listing with no read marker (repeat)")
	fs.Var(&forbid, "forbid", "<--flag>=<reason>: a flag always refused (repeat)")
	fs.Var(&targets, "target", "<--flag>=<kind>: a flag that names a target (repeat)")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() > 0 || *from == "" || *listing == "" || *packID == "" || *versions == "" || len(commands) == 0 {
		fmt.Fprintln(stderr, "tg: usage: tg packs generate --from sf|twg|mcp|gcx|rd|m365 --listing <file> --pack <id> --versions <range> --command <path>... (tg help)")
		return exitUsage
	}
	fm, err := pairs("forbid", forbid)
	if err == nil {
		var tm map[string]string
		var mm map[string]string
		if tm, err = pairs("target", targets); err == nil {
			mm, err = pairs("map", maps)
		}
		if err == nil {
			var l *discover.Listing
			if l, err = readListing(*from, *listing, *describe, discover.MCPOptions{Prefix: *prefix, Map: mm}); err == nil {
				var data []byte
				data, err = discover.Generate(l, discover.Options{Pack: *packID, Versions: *versions, Commands: commands,
					Reads: reads, Forbid: fm, Targets: tm, Source: *from + " listing " + baseName(*listing)})
				if err == nil {
					if *out == "" {
						_, err = stdout.Write(data)
					} else {
						err = os.WriteFile(*out, data, 0o644)
					}
				}
			}
		}
	}
	if err != nil {
		fmt.Fprintf(stderr, "tg: %v\n", err)
		return exitFailed
	}
	return exitOK
}

// runPacksDiff prints the discovery diff of two listings.
func runPacksDiff(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("tg packs diff", flag.ContinueOnError)
	fs.SetOutput(stderr)
	from := fs.String("from", "", "listing format: sf, twg, mcp, gcx, rd or m365")
	prefix := fs.String("prefix", "", "mcp only: cut this from the start of tool names")
	oldFile := fs.String("old", "", "the listing of the older version")
	newFile := fs.String("new", "", "the listing of the newer version")
	oldDesc := fs.String("old-describe", "", "twg only: describe folder of the older version")
	newDesc := fs.String("new-describe", "", "twg only: describe folder of the newer version")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() > 0 || *from == "" || *oldFile == "" || *newFile == "" {
		fmt.Fprintln(stderr, "tg: usage: tg packs diff --from sf|twg|mcp|gcx|rd|m365 --old <file> --new <file> [--old-describe <folder>] [--new-describe <folder>] [--json]")
		return exitUsage
	}
	mo := discover.MCPOptions{Prefix: *prefix}
	old, err := readListing(*from, *oldFile, *oldDesc, mo)
	if err != nil {
		fmt.Fprintf(stderr, "tg: %s: %v\n", *oldFile, err)
		return exitFailed
	}
	cur, err := readListing(*from, *newFile, *newDesc, mo)
	if err != nil {
		fmt.Fprintf(stderr, "tg: %s: %v\n", *newFile, err)
		return exitFailed
	}
	d := discover.Diff(old, cur)
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(d)
		return exitOK
	}
	d.Write(stdout)
	return exitOK
}

func baseName(p string) string {
	p = strings.ReplaceAll(p, `\`, "/")
	return p[strings.LastIndex(p, "/")+1:]
}
