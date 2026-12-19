package main

import (
	"slices"
	"strings"
	"testing"
)

// TestHostsFileByteOrderMark (D151): one byte order mark at the very start
// of a hosts file is an encoding mark and loads as before; one anywhere
// else, or two at the start, is refused, naming the code point.
func TestHostsFileByteOrderMark(t *testing.T) {
	bom := string(rune(0xFEFF))
	h, err := loadHostsFile(writeHosts(t, bom+validHosts))
	if err != nil {
		t.Fatalf("a leading byte order mark: %v", err)
	}
	plain, err := loadHostsFile(writeHosts(t, validHosts))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(h.Connections, plain.Connections) {
		t.Errorf("with a byte order mark %+v, without %+v", h.Connections, plain.Connections)
	}
	for name, text := range map[string]string{
		"two at the start": bom + bom + validHosts,
		"in the middle":    strings.Replace(validHosts, "glab", "gl"+bom+"ab", 1),
		"in a comment":     strings.Replace(validHosts, "# in the order", "# in"+bom+" the order", 1),
		"after a newline":  "\n" + bom + validHosts,
	} {
		_, err := loadHostsFile(writeHosts(t, text))
		if err == nil || !strings.Contains(err.Error(), "U+FEFF") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
